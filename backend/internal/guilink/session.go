package guilink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

var errClosed = errors.New("Hub との接続が切れました")

// session is one connection to the Hub.
type session struct {
	client  *hubconn.Client
	ws      *websocket.Conn
	writing sync.Mutex

	mu      sync.Mutex
	next    int64
	pending map[int64]chan *protocol.Message
	closed  bool
	// What the Hub says about where things are. A wrong answer makes an
	// instruction fail, but cannot make a node carry out another one.
	runs   map[string]string
	owners map[string]string
	// asked are the approval requests as the nodes signed them.
	asked map[string]askedPermission
}

type askedPermission struct{ node, digest string }

func (l *Link) open(ctx context.Context, address string, registry *trust.Registry) error {
	client, err := hubconn.Dial(l.ownKey(), address, registry.Hub())
	if err != nil {
		return err
	}
	log, err := client.Devices(ctx)
	if err != nil {
		return explain(err)
	}
	if _, err := l.store.Follow(log); err != nil {
		return err
	}
	ws, err := client.WebSocket(ctx)
	if err != nil {
		return err
	}
	if l.store.HubURL() != address {
		if err := l.store.Pin(address, l.store.Registry()); err != nil {
			_ = ws.Close()
			return err
		}
	}
	s := &session{
		client: client, ws: ws, pending: map[int64]chan *protocol.Message{},
		runs: map[string]string{}, owners: map[string]string{}, asked: map[string]askedPermission{},
	}
	l.mu.Lock()
	old := l.session
	l.session = s
	l.answered = map[string]answeredPairing{}
	l.mu.Unlock()
	if old != nil {
		old.close()
	}
	go l.read(s)
	return nil
}

func (s *session) close() {
	_ = s.ws.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for id, answer := range s.pending {
		delete(s.pending, id)
		close(answer)
	}
}

func (l *Link) read(s *session) {
	for {
		_, data, err := s.ws.ReadMessage()
		if err != nil {
			break
		}
		message, err := protocol.Parse(data)
		if err != nil {
			continue
		}
		if message.IsNotification() {
			l.notified(s, message)
			continue
		}
		var id int64
		if json.Unmarshal(message.ID, &id) != nil {
			continue
		}
		s.mu.Lock()
		if answer := s.pending[id]; answer != nil {
			delete(s.pending, id)
			answer <- message
		}
		s.mu.Unlock()
	}
	s.close()
	l.mu.Lock()
	current := l.session == s
	if current {
		l.session = nil
	}
	l.mu.Unlock()
	if current {
		l.emit("hub-closed", nil)
	}
}

func (l *Link) notified(s *session, message *protocol.Message) {
	var payload any = message.Params
	switch message.Method {
	case "devices.changed":
		var body struct {
			Log []trust.Signed `json:"log"`
		}
		err := json.Unmarshal(message.Params, &body)
		if err == nil {
			_, err = l.store.Follow(body.Log)
		}
		if err != nil {
			l.emit("problem", err.Error())
			return
		}
		payload = nil
	case "hub.nodes_changed":
		s.learnNodes(message.Params)
	case "session.permission_requested":
		// The list is read again, and checked there.
		payload = nil
	}
	l.emit("hub-event", map[string]any{"method": message.Method, "params": payload})
}

func (s *session) learnNodes(raw json.RawMessage) {
	var body struct {
		Nodes []struct {
			NodeID string `json:"node_id"`
			Run    string `json:"run"`
		} `json:"nodes"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, node := range body.Nodes {
		s.runs[node.NodeID] = node.Run
	}
}

func (s *session) learnSessions(raw json.RawMessage) {
	var body struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			NodeID    string `json:"node_id"`
		} `json:"sessions"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range body.Sessions {
		s.owners[item.SessionID] = item.NodeID
	}
}

// call waits as long as the Hub does: it times out nodes itself, and a prompt
// answers only when its turn ends.
func (s *session) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}
	answer := make(chan *protocol.Message, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errClosed
	}
	s.next++
	id := s.next
	s.pending[id] = answer
	s.mu.Unlock()
	data, err := protocol.MarshalRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	s.writing.Lock()
	_ = s.ws.SetWriteDeadline(time.Now().Add(time.Minute))
	err = s.ws.WriteMessage(websocket.TextMessage, data)
	s.writing.Unlock()
	if err != nil {
		_ = s.ws.Close()
		return nil, errClosed
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case message, ok := <-answer:
		if !ok {
			return nil, errClosed
		}
		if message.Error != nil {
			return nil, errors.New(message.Error.Message)
		}
		return message.Result, nil
	}
}

// instructionOf names what the node does for a request of the screens; empty
// when the Hub answers it.
func instructionOf(method string) string {
	switch method {
	case "nodes.list", "sessions.list", "sessions.subscribe", "sessions.unsubscribe", "sessions.set_title", "sessions.set_archived":
		return ""
	case "permissions.respond":
		return "agent.permission_respond"
	}
	if operation, ok := strings.CutPrefix(method, "nodes."); ok {
		if strings.HasPrefix(operation, "sidecar_") {
			return "agent." + operation
		}
		return "agent.node_" + operation
	}
	if operation, ok := strings.CutPrefix(method, "sessions."); ok {
		return "agent.session_" + operation
	}
	return ""
}

func (l *Link) rpc(ctx context.Context, s *session, method string, raw json.RawMessage) (any, error) {
	if instruction := instructionOf(method); instruction != "" {
		return l.instruct(ctx, s, instruction, raw)
	}
	result, err := s.call(ctx, method, raw)
	if err != nil {
		return nil, err
	}
	switch method {
	case "nodes.list":
		s.learnNodes(result)
	case "sessions.list":
		s.learnSessions(result)
	case "permissions.list":
		return l.permissions(s, result)
	}
	return result, nil
}

// permissions shows each request as its node signed it. One that a node did not
// sign is reported, never shown: approving it would approve something else.
func (l *Link) permissions(s *session, raw json.RawMessage) (any, error) {
	var body struct {
		Permissions []struct {
			Request trust.Signed `json:"request"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	registry := l.store.Registry()
	asked := map[string]askedPermission{}
	result := []map[string]any{}
	for _, item := range body.Permissions {
		var request map[string]any
		member, ok := registry.Active(item.Request.Signer)
		if !ok || member.Role != trust.RoleNode || item.Request.Open(trust.PurposePermission, &request) != nil {
			return nil, errors.New("Hub から届いた承認の依頼は、登録済みの PC が出したものと確認できません")
		}
		asked[fmt.Sprint(request["session_id"], ":", request["request_id"])] = askedPermission{node: member.Name, digest: item.Request.Digest()}
		result = append(result, request)
	}
	s.mu.Lock()
	s.asked = asked
	s.mu.Unlock()
	return map[string]any{"permissions": result}, nil
}

func (l *Link) instruct(ctx context.Context, s *session, method string, raw json.RawMessage) (any, error) {
	params := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
	}
	text := func(name string) (value string) {
		_ = json.Unmarshal(params[name], &value)
		return value
	}
	var name string
	aboutSession := strings.HasPrefix(method, "agent.session_") && method != "agent.session_create"
	switch {
	case method == "agent.permission_respond":
		s.mu.Lock()
		asked, ok := s.asked[text("session_id")+":"+text("request_id")]
		s.mu.Unlock()
		if !ok {
			return nil, errors.New("この承認の依頼はもうありません")
		}
		name = asked.node
		params["request"], _ = json.Marshal(asked.digest)
	case aboutSession:
		owner, err := s.owner(ctx, text("session_id"))
		if err != nil {
			return nil, err
		}
		name = owner
	default:
		name = text("node_id")
		delete(params, "node_id")
	}
	registry := l.store.Registry()
	node, ok := registry.Node(name)
	if !ok {
		return nil, fmt.Errorf("PC %s は登録されていません", name)
	}
	s.mu.Lock()
	run := s.runs[name]
	s.mu.Unlock()
	if run == "" {
		return nil, fmt.Errorf("PC %s はオンラインではありません", name)
	}
	data, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	// The Hub keeps track of sessions and approvals; the rest is not its business.
	private := !strings.HasPrefix(method, "agent.session_") && method != "agent.permission_respond"
	signed, err := l.ownKey().SignInstruction(registry, node, run, method, data, private)
	if err != nil {
		return nil, err
	}
	reply, err := s.call(ctx, "nodes.instruct", map[string]any{"instruction": signed})
	if err != nil {
		return nil, err
	}
	var answer trust.Signed
	if err := json.Unmarshal(reply, &answer); err != nil {
		return nil, err
	}
	result, err := trust.OpenAnswer(node, signed, answer)
	if err != nil {
		return nil, err
	}
	if method == "agent.session_create" {
		var created struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(result, &created) == nil {
			s.mu.Lock()
			s.owners[created.SessionID] = name
			s.mu.Unlock()
		}
	}
	return result, nil
}

func (s *session) owner(ctx context.Context, id string) (string, error) {
	find := func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.owners[id]
	}
	if owner := find(); owner != "" {
		return owner, nil
	}
	list, err := s.call(ctx, "sessions.list", map[string]any{"limit": 1000})
	if err != nil {
		return "", err
	}
	s.learnSessions(list)
	if owner := find(); owner != "" {
		return owner, nil
	}
	return "", fmt.Errorf("セッション %s が見つかりません", id)
}
