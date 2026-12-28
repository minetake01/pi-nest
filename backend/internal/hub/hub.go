// Package hub keeps and shares what all nodes have in common — the event log,
// projects, sessions, memory and definitions — and joins a GUI and a node that
// cannot reach each other. A node uses the same code for its own record.
package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/memory"
	"github.com/minetake01/pi-nest/backend/internal/memoryrunner"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// Version is set by the release build.
var Version = "dev"

type Options struct {
	// Node is set when this is a node's own record instead of the Hub.
	Node  *OwnNode
	DB    *hubdb.DB
	Blobs blob.Store
	// Dir holds the access tokens.
	Dir string
	Key *trust.Key
	// Devices is the Hub's copy of the device log. SetupCode admits the first
	// GUI while it is empty.
	Devices   *trust.Store
	SetupCode string
	// Models and Runner are the Hub's own model access and the Memory Runner
	// that uses it.
	Models            *modelhost.Host
	Runner            *memoryrunner.Runner
	Memory            *memory.Store
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	Logger            func(string)
}

type Hub struct {
	Options
	tokens      *tokenStore
	pairings    *pairings
	enrolling   sync.Mutex
	definitions *definitionStore
	nodes       *nodeRegistry
	stream      *eventStream
	turns       *Turns
	relay       *relay
	tunnels     *tunnels
	startedAt   string
}

// Turns knows which sessions have a turn running and which wait for a person.
// A session has one turn at a time: a second one is refused, never queued.
type Turns struct {
	mu      sync.Mutex
	running map[string]turn
	// resumed are the turns a node began by itself, because a job ended. They
	// are kept apart: one can begin before the answer to the last prompt is in.
	resumed     map[string]turn
	permissions map[string][]permission
}

type turn struct{ owner, startedAt string }

type permission struct {
	requestID string
	params    domain.Object
}

func NewTurns() *Turns {
	return &Turns{running: map[string]turn{}, resumed: map[string]turn{}, permissions: map[string][]permission{}}
}

func (t *Turns) begin(sessionID, owner string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, turns := range []map[string]turn{t.running, t.resumed} {
		if current, ok := turns[sessionID]; ok {
			return domain.WriterLockConflict(sessionID, current.owner, current.startedAt)
		}
	}
	t.running[sessionID] = turn{owner: owner, startedAt: domain.Now()}
	return nil
}

func (t *Turns) end(sessionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.running, sessionID)
	if _, ok := t.resumed[sessionID]; !ok {
		// A turn that ended is no longer waiting for anyone.
		delete(t.permissions, sessionID)
	}
}

// resume notes a turn that a node began by itself over the given connection.
func (t *Turns) resume(sessionID, connection string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resumed[sessionID] = turn{owner: connection, startedAt: domain.Now()}
}

// settle ends such a turn, and reports whether there was one.
func (t *Turns) settle(sessionID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.resumed[sessionID]; !ok {
		return false
	}
	delete(t.resumed, sessionID)
	delete(t.permissions, sessionID)
	return true
}

// lose ends the turns whose connection is gone, and reports whether there were
// any.
func (t *Turns) lose(connection string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	lost := false
	for sessionID, current := range t.resumed {
		if current.owner == connection {
			delete(t.resumed, sessionID)
			delete(t.permissions, sessionID)
			lost = true
		}
	}
	return lost
}

// Idle reports whether no session has a turn running.
func (t *Turns) Idle() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.running) == 0 && len(t.resumed) == 0
}

func (t *Turns) status(sessionID string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.permissions[sessionID]) > 0 {
		return "awaiting_approval"
	}
	if _, ok := t.running[sessionID]; ok {
		return "active"
	}
	if _, ok := t.resumed[sessionID]; ok {
		return "active"
	}
	return "idle"
}

func (t *Turns) ask(sessionID, requestID string, params domain.Object) {
	t.decided(sessionID, requestID)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.permissions[sessionID] = append(t.permissions[sessionID], permission{requestID: requestID, params: params})
}

// decided drops the request, and reports whether it was waiting.
func (t *Turns) decided(sessionID, requestID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	before := len(t.permissions[sessionID])
	t.permissions[sessionID] = slices.DeleteFunc(t.permissions[sessionID], func(p permission) bool { return p.requestID == requestID })
	left := len(t.permissions[sessionID])
	if left == 0 {
		delete(t.permissions, sessionID)
	}
	return left < before
}

func (t *Turns) waiting() []domain.Object {
	t.mu.Lock()
	defer t.mu.Unlock()
	result := []domain.Object{}
	for _, requests := range t.permissions {
		for _, request := range requests {
			result = append(result, request.params)
		}
	}
	return result
}

func New(options Options, turns *Turns) (*Hub, error) {
	tokens, err := openTokens(options.Dir)
	if err != nil {
		return nil, err
	}
	hub := &Hub{
		Options: options, tokens: tokens, pairings: &pairings{waiting: map[string]*pairing{}}, turns: turns,
		definitions: &definitionStore{blobs: options.Blobs},
		nodes:       &nodeRegistry{}, stream: newEventStream(options.DB), tunnels: newTunnels(),
		startedAt: domain.Now(),
	}
	hub.relay = newRelay(hub)
	return hub, nil
}

func (h *Hub) Close() {
	h.relay.close()
	h.tunnels.close()
}

// ensure makes sure that a node's own record holds a session that is asked for.
func (h *Hub) ensure(ctx context.Context, sessionID string) error {
	if h.Node == nil {
		return nil
	}
	return h.Node.Ensure(ctx, sessionID)
}

func (h *Hub) log(format string, args ...any) { h.Logger(fmt.Sprintf("[hub] "+format, args...)) }

// appendEvent accepts an event only for the node that owns its session. The
// first event of an unknown session creates the session.
func (h *Hub) appendEvent(ctx context.Context, value any, boundNode string, epoch *int64) (domain.Event, error) {
	event, err := domain.ParseEvent(value)
	if err != nil {
		return event, err
	}
	node := event.Meta.NodeID
	if boundNode != "" && node != boundNode {
		return event, domain.Invalid("event.meta.node_id", "must equal the authenticated node "+boundNode)
	}
	if epoch != nil {
		if active, ok := h.nodes.epoch(node); ok && active != *epoch {
			return event, domain.StaleNodeEpoch(node, *epoch)
		}
	}
	session, err := h.DB.Session(ctx, event.SessionID)
	if err != nil {
		return event, err
	}
	if session == nil {
		created := domain.Session{SessionID: event.SessionID, NodeID: node, ProjectID: event.Meta.ProjectID, CreatedAt: event.Ts}
		if cwd, ok := event.Payload["cwd"].(string); ok && event.Kind == "session_meta" {
			created.Cwd = &cwd
		}
		if session, err = h.DB.EnsureSession(ctx, created); err != nil {
			return event, err
		}
	}
	if session.NodeID != node {
		return event, domain.SessionBindingConflict(event.SessionID, session.NodeID, node)
	}
	if err := h.stream.append(ctx, event); err != nil {
		return event, err
	}
	if event.Kind == "user_message" {
		// The first one names an untitled session.
		h.relay.sessionsChanged()
	}
	if event.Kind == "permission" {
		// The node records every decision, also one that no person made.
		if id, _ := event.Payload["request_id"].(string); h.turns.decided(event.SessionID, id) {
			h.relay.sessionsChanged()
		}
	}
	return event, nil
}

type sessionQuery struct {
	// project filters when hasProject is set; nil then means "in no project".
	project    *string
	hasProject bool
	status     string
	limit      int
}

const (
	defaultSessionLimit = 100
	maxSessionLimit     = 1000
)

func (h *Hub) sessions(ctx context.Context, query sessionQuery) ([]domain.SessionSummary, error) {
	if query.limit == 0 {
		query.limit = defaultSessionLimit
	}
	if query.limit < 1 || query.limit > maxSessionLimit {
		return nil, domain.Invalid("limit", fmt.Sprintf("must be an integer between 1 and %d", maxSessionLimit))
	}
	sessions, err := h.DB.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	matching := sessions[:0]
	for _, session := range sessions {
		session.Status = h.turns.status(session.SessionID)
		sameProject := (session.ProjectID == nil) == (query.project == nil) && (query.project == nil || *query.project == *session.ProjectID)
		if (query.hasProject && !sameProject) || (query.status != "" && session.Status != query.status) {
			continue
		}
		matching = append(matching, session)
	}
	slices.SortFunc(matching, func(a, b domain.SessionSummary) int {
		// Nodes and the Hub write different precisions, so the text does not order them.
		left, _ := domain.ParseTime(a.UpdatedAt)
		right, _ := domain.ParseTime(b.UpdatedAt)
		if order := right.Compare(left); order != 0 {
			return order
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
	return matching[:min(query.limit, len(matching))], nil
}

// eventStream delivers appended events to subscribers. One lock covers append
// and subscribe, so nothing can slip between a replay and the live events.
// Sinks only queue, so holding it while delivering is safe.
type eventStream struct {
	db   *hubdb.DB
	mu   sync.Mutex
	next int
	subs map[string]map[int]func(domain.Event)
}

func newEventStream(db *hubdb.DB) *eventStream {
	return &eventStream{db: db, subs: map[string]map[int]func(domain.Event){}}
}

func (s *eventStream) append(ctx context.Context, event domain.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.AppendEvent(ctx, event); err != nil {
		return err
	}
	for _, sink := range s.subs[event.SessionID] {
		sink(event)
	}
	return nil
}

// subscribe calls ready once the replay is known to be possible, then sends
// the replay and every later event to sink.
func (s *eventStream) subscribe(ctx context.Context, sessionID string, after *string, ready func(), sink func(domain.Event)) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	replay := []domain.Event{}
	for cursor := after; ; {
		const page = 500
		events, err := s.db.ReadEvents(ctx, hubdb.EventQuery{SessionID: &sessionID, AfterEventID: cursor, Limit: page})
		if err != nil {
			return nil, err
		}
		replay = append(replay, events...)
		if len(events) < page {
			break
		}
		cursor = &events[len(events)-1].EventID
	}
	ready()
	for _, event := range replay {
		sink(event)
	}
	s.next++
	id := s.next
	if s.subs[sessionID] == nil {
		s.subs[sessionID] = map[int]func(domain.Event){}
	}
	s.subs[sessionID][id] = sink
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs[sessionID], id)
		if len(s.subs[sessionID]) == 0 {
			delete(s.subs, sessionID)
		}
	}, nil
}

// handleModels answers the GUI's requests about the Hub's own models and the
// Memory Runner. ok is false for a method that is something else.
func (h *Hub) handleModels(ctx context.Context, method string, raw json.RawMessage) (result any, ok bool, err error) {
	operation, ok := strings.CutPrefix(method, "hub.")
	if !ok {
		return nil, false, nil
	}
	switch operation {
	case "models":
		return map[string]any{"models": h.Models.Models(), "connections": h.Models.Connections(false)}, true, nil
	case "settings":
		return h.Models.View(), true, nil
	case "memory_runner":
		return h.Runner.Status(), true, nil
	case "set_memory_runner":
		var settings memoryrunner.Settings
		if err := json.Unmarshal(raw, &settings); err != nil {
			return nil, true, domain.Invalid("params", err.Error())
		}
		if err := h.Runner.Configure(settings); err != nil {
			return nil, true, err
		}
		return h.Runner.Status(), true, nil
	}
	return h.Models.Handle(ctx, operation, raw)
}
