package guilink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/conn"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// What a node keeps is asked of the node. The Hub is asked for what all PCs
// share, and for the records of nodes that cannot be reached.

const (
	pingInterval = 5 * time.Second
	pingTimeout  = 15 * time.Second
)

// watch closes a connection whose other end went silent, as after a power cut.
func (l *Link) watch(s *session) {
	for {
		select {
		case <-s.life.Done():
			return
		case <-time.After(pingInterval):
		}
		ctx, cancel := context.WithTimeout(s.life, pingTimeout)
		err := s.ping(ctx)
		cancel()
		if err != nil {
			s.close()
			return
		}
	}
}

// lost follows the end of a connection.
func (l *Link) lost(s *session) {
	l.mu.Lock()
	wasHub, wasNode := l.session == s, false
	if wasHub {
		l.session = nil
	}
	for _, p := range l.peers {
		if p.session == s {
			p.session, wasNode = nil, true
		}
	}
	attempt, stays := l.attempt, l.canStay()
	l.mu.Unlock()
	switch {
	case wasHub && !stays:
		l.emit("hub-closed", "Hub との接続が切れました")
	case wasHub:
		l.tellLinks()
		go l.reconnect(attempt)
	case wasNode:
		l.tellLinks()
	}
}

// reconnect tries until the Hub is back, or until the person connects anew.
func (l *Link) reconnect(attempt int) {
	told := false
	for delay := minRetry; ; delay = min(2*delay, maxRetry) {
		select {
		case <-l.life.Done():
			return
		case <-time.After(delay):
		}
		l.mu.Lock()
		obsolete := l.attempt != attempt || l.session != nil
		l.mu.Unlock()
		if obsolete {
			return
		}
		ctx, cancel := context.WithTimeout(l.life, 30*time.Second)
		err := l.open(ctx, l.store.HubURL(), l.store.Registry(), attempt)
		cancel()
		if err == nil {
			return
		}
		if reason := refusal(err); reason != "" {
			l.emit("hub-closed", reason)
			return
		}
		if problem := mismatch(""); errors.As(err, &problem) && !told {
			told = true
			l.emit("problem", problem.Error())
		}
	}
}

// refusal says why trying again would not help; empty while the Hub is only away.
func refusal(err error) string {
	var refused *conn.Error
	var log trust.LogRefused
	switch {
	case errors.Is(err, trust.ErrOtherPeer):
		return "この場所にあるのは、いままで使っていた Hub ではありません。Hub を入れ替えた覚えがなければ、登録せずに接続先を確かめてください"
	case errors.As(err, &refused) && refused.Status == http.StatusUnauthorized:
		return "この GUI の登録は取り消されています"
	case errors.As(err, &log):
		return err.Error() + "。Hub をバックアップから戻した覚えがなければ、登録せずに Hub を調べてください"
	}
	return ""
}

// ownerOf names the node a session belongs to.
func (l *Link) ownerOf(ctx context.Context, id string) (string, error) {
	sides := l.sides()
	if len(sides) == 0 {
		return "", errNoHub
	}
	for _, s := range sides {
		if owner := s.owner(id); owner != "" {
			return owner, nil
		}
	}
	for _, s := range sides {
		if _, err := l.ask(ctx, s, "sessions.list", listAll); err != nil && s.life.Err() == nil {
			return "", err
		}
		if owner := s.owner(id); owner != "" {
			return owner, nil
		}
	}
	return "", fmt.Errorf("セッション %s が見つかりません", id)
}

// ofSession is who can tell of a session: its node, or else the Hub.
func (l *Link) ofSession(ctx context.Context, id string) (*session, error) {
	owner, err := l.ownerOf(ctx, id)
	if err != nil {
		return nil, err
	}
	if s := l.node(owner); s != nil {
		return s, nil
	}
	return l.connected()
}

var listAll = json.RawMessage(`{"limit":1000}`)

// ask calls one side and learns from what it lists.
func (l *Link) ask(ctx context.Context, s *session, method string, params any) (json.RawMessage, error) {
	result, err := s.call(ctx, method, params)
	if err == nil {
		switch method {
		case "nodes.list":
			l.learnNodes(s, result)
		case "sessions.list":
			s.learnSessions(result)
		}
	}
	return result, err
}

type item map[string]json.RawMessage

func (i item) text(name string) (value string) {
	_ = json.Unmarshal(i[name], &value)
	return value
}

// sides are the nodes and behind them the Hub, whose word counts where no node
// has said anything.
func (l *Link) sides() []*session {
	sides := l.nodes()
	if hub := l.hub(); hub != nil {
		sides = append(sides, hub)
	}
	return sides
}

// gather reads a list from all given sides at once, and keeps their order. One
// that goes away meanwhile has nothing to add; its end is told separately.
func gather[T any](sides []*session, field string, read func(*session) (json.RawMessage, error)) ([]T, error) {
	if len(sides) == 0 {
		return nil, errNoHub
	}
	type answer struct {
		items []T
		err   error
	}
	answers := make([]chan answer, len(sides))
	for index, s := range sides {
		done := make(chan answer, 1)
		answers[index] = done
		go func() {
			raw, err := read(s)
			var body map[string][]T
			if err == nil {
				err = json.Unmarshal(raw, &body)
			} else if s.life.Err() != nil {
				err = nil
			}
			done <- answer{body[field], err}
		}()
	}
	result := []T{}
	var failed error
	for _, done := range answers {
		answer := <-done
		result = append(result, answer.items...)
		if failed == nil {
			failed = answer.err
		}
	}
	return result, failed
}

// unique keeps the first item of each id.
func unique(items []item, key string) []item {
	known := map[string]bool{}
	return slices.DeleteFunc(items, func(entry item) bool {
		id := entry.text(key)
		seen := known[id]
		known[id] = true
		return seen
	})
}

func newestFirst(items []item, field string) {
	slices.SortStableFunc(items, func(a, b item) int {
		left, _ := domain.ParseTime(a.text(field))
		right, _ := domain.ParseTime(b.text(field))
		return right.Compare(left)
	})
}

func (l *Link) list(ctx context.Context, method string, params json.RawMessage) (any, error) {
	read := func(s *session) (json.RawMessage, error) { return l.ask(ctx, s, method, params) }
	switch method {
	case "nodes.list":
		nodes, err := gather[item](l.sides(), "nodes", read)
		nodes = unique(nodes, "node_id")
		for _, entry := range nodes {
			// Online means here that this GUI can use it.
			s := l.node(entry.text("node_id"))
			entry["online"], _ = json.Marshal(s != nil)
			entry["direct"], _ = json.Marshal(s != nil && !s.tunnel)
		}
		return map[string]any{"nodes": nodes}, err
	case "sessions.list":
		sessions, err := gather[item](l.sides(), "sessions", read)
		sessions = unique(sessions, "session_id")
		newestFirst(sessions, "updated_at")
		return map[string]any{"sessions": sessions}, err
	}
	// Only a node that is connected can be answered.
	nodes := l.nodes()
	if len(nodes) == 0 {
		return l.permissions(nil)
	}
	asked, err := gather[trust.Signed](nodes, "permissions", read)
	if err != nil {
		return nil, err
	}
	return l.permissions(asked)
}

func (l *Link) get(ctx context.Context, path string) (any, error) {
	address, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	read := func(s *session) (json.RawMessage, error) {
		var result json.RawMessage
		ctx, cancel := s.within(ctx)
		defer cancel()
		err := s.client.JSON(ctx, http.MethodGet, path, nil, &result)
		return result, err
	}
	parts := strings.Split(strings.Trim(address.Path, "/"), "/")
	sessionID := ""
	switch {
	case address.Path == "/api/events":
		sessionID = address.Query().Get("session_id")
	case len(parts) == 4 && parts[1] == "sessions":
		sessionID = parts[2]
	}
	switch {
	case sessionID != "":
		s, err := l.ofSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		return read(s)
	case address.Path == "/api/projects":
		sides := l.sides()
		// The Hub has the present names.
		slices.Reverse(sides)
		projects, err := gather[item](sides, "projects", read)
		return map[string]any{"projects": unique(projects, "project_id")}, err
	case address.Path == "/api/events/search":
		events, err := gather[item](l.sides(), "events", read)
		events = unique(events, "event_id")
		newestFirst(events, "ts")
		return map[string]any{"events": events}, err
	case len(parts) == 3 && (parts[1] == "events" || parts[1] == "snapshots"):
		return firstOf(l.keepers(), read)
	}
	hub, err := l.connected()
	if err != nil {
		return nil, err
	}
	return read(hub)
}

// keepers are those who may have a thing that is asked for by its id. The Hub
// has nearly all, so the nodes of other PCs are asked last.
func (l *Link) keepers() []*session {
	sides := l.nodes()
	if hub := l.hub(); hub != nil {
		at := 0
		if len(sides) > 0 && sides[0].node == l.ownName() {
			at = 1
		}
		sides = slices.Insert(sides, at, hub)
	}
	return sides
}

func firstOf[T any](sides []*session, read func(*session) (T, error)) (found T, err error) {
	err = errNoHub
	for _, s := range sides {
		if found, err = read(s); err == nil {
			return found, nil
		}
	}
	return found, err
}

func (l *Link) image(ctx context.Context, digest string) (any, error) {
	return firstOf(l.keepers(), func(s *session) ([]byte, error) {
		ctx, cancel := s.within(ctx)
		defer cancel()
		return s.client.Snapshot(ctx, digest)
	})
}

func (l *Link) ownName() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ownNode.Name
}

// subscribe remembers whom it asked, as the connection to a node can change. It
// takes the place of an earlier subscription.
func (l *Link) subscribe(ctx context.Context, id string, raw json.RawMessage) (any, error) {
	about, _ := json.Marshal(map[string]any{"session_id": id})
	if _, err := l.unsubscribe(ctx, id, about); err != nil {
		return nil, err
	}
	s, err := l.ofSession(ctx, id)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.subscribed[id] = s
	l.mu.Unlock()
	return s.call(ctx, "sessions.subscribe", raw)
}

func (l *Link) unsubscribe(ctx context.Context, id string, raw json.RawMessage) (any, error) {
	l.mu.Lock()
	s := l.subscribed[id]
	delete(l.subscribed, id)
	l.mu.Unlock()
	if s == nil || s.life.Err() != nil {
		return map[string]any{"ok": true}, nil
	}
	return s.call(ctx, "sessions.unsubscribe", raw)
}
