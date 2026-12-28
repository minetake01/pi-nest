package guilink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/conn"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/operation"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/trust"
	"github.com/minetake01/pi-nest/backend/internal/version"
)

var (
	errClosed = errors.New("Hub との接続が切れました")
)

// mismatch means that the Hub is another version. It is told, and passes when
// either side is updated.
type mismatch string

func (m mismatch) Error() string { return string(m) }

// session is one connection, to the Hub or to a node.
type session struct {
	// node is the name of the node at the other end, empty for the Hub.
	node string
	// tunnel says that the connection to the node runs through the Hub.
	tunnel bool
	// life ends with the connection.
	life    context.Context
	end     context.CancelFunc
	client  *conn.Client
	ws      *websocket.Conn
	writing sync.Mutex

	mu      sync.Mutex
	next    int64
	pending map[int64]chan *protocol.Message
	// pings are those of the calls that only see whether the other end is there.
	pings int
	// reads are the requests besides the WebSocket.
	reads  int
	closed bool
	// What the other end says about where things are. A wrong answer makes an
	// instruction fail, but cannot make a node carry out another one.
	runs   map[string]string
	owners map[string]string
}

// askedPermission is an approval request as its node signed it.
type askedPermission struct{ node, digest string }

func newSession(client *conn.Client, ws *websocket.Conn) *session {
	life, end := context.WithCancel(context.Background())
	return &session{
		life: life, end: end, client: client, ws: ws, pending: map[int64]chan *protocol.Message{},
		runs: map[string]string{}, owners: map[string]string{},
	}
}

// within ends a request together with the connection.
func (s *session) within(ctx context.Context) (context.Context, context.CancelFunc) {
	s.mu.Lock()
	s.reads++
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.life, cancel)
	return ctx, func() {
		stop()
		cancel()
		s.mu.Lock()
		s.reads--
		s.mu.Unlock()
	}
}

// atHub is for the connection to the Hub.
func (s *session) atHub() *hubclient.Client { return &hubclient.Client{Client: s.client} }

func (s *session) lostError() error {
	if s.node != "" {
		return fmt.Errorf("ノード %s との接続が切れました", s.node)
	}
	return errClosed
}

// idle says that no answer is awaited over the connection.
func (s *session) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads == 0 && len(s.pending) <= s.pings
}

func (s *session) ping(ctx context.Context) error {
	count := func(change int) {
		s.mu.Lock()
		s.pings += change
		s.mu.Unlock()
	}
	count(1)
	defer count(-1)
	_, err := s.call(ctx, "hello", nil)
	return err
}

// open connects to the Hub, unless the person has begun another attempt.
func (l *Link) open(ctx context.Context, address string, registry *trust.Registry, attempt int) error {
	client, err := hubclient.Dial(l.ownKey(), address, registry.Hub())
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
	protocol, err := client.Protocol(ctx)
	if err != nil {
		return err
	}
	if problem := version.Mismatch(protocol, "この GUI"); problem != "" {
		return mismatch(problem)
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
	s := newSession(client.Client, ws)
	l.mu.Lock()
	if l.attempt != attempt {
		l.mu.Unlock()
		s.close()
		return errClosed
	}
	old := l.session
	l.session = s
	l.answered = map[string]answeredPairing{}
	l.mu.Unlock()
	if old != nil {
		old.close()
	}
	go l.read(s)
	go l.watch(s)
	l.tellLinks()
	l.followNodes()
	go func() {
		ctx, cancel := context.WithTimeout(s.life, pingTimeout)
		defer cancel()
		// It says where the nodes are.
		_, _ = l.ask(ctx, s, "nodes.list", nil)
		l.wakePeers()
	}()
	return nil
}

func (s *session) close() {
	s.end()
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
	s.client.CloseIdle()
	l.lost(s)
}

func (l *Link) notified(s *session, message *protocol.Message) {
	if s.node != "" && message.Method == "pairings.changed" {
		// Only the Hub has pairings.
		return
	}
	var payload any = message.Params
	switch message.Method {
	case "devices.changed":
		var body struct {
			Log []trust.Signed `json:"log"`
		}
		err := json.Unmarshal(message.Params, &body)
		if err == nil && s.node != "" && len(body.Log) <= len(l.store.Registry().Log()) {
			// A node only repeats what it was told.
			return
		}
		if err == nil {
			_, err = l.store.Follow(body.Log)
		}
		if err != nil {
			l.emit("problem", err.Error())
			return
		}
		l.followNodes()
		for _, node := range l.nodes() {
			if node != s {
				go l.shareDevices(node)
			}
		}
		payload = nil
	case "nodes.changed":
		l.learnNodes(s, message.Params)
	}
	l.emit("hub-event", map[string]any{"method": message.Method, "params": payload})
}

func (l *Link) learnNodes(s *session, raw json.RawMessage) {
	if s.node == "" {
		l.learnPlaces(raw)
		return
	}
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
		return nil, s.lostError()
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
		return nil, s.lostError()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case message, ok := <-answer:
		if !ok {
			return nil, s.lostError()
		}
		if message.Error != nil {
			return nil, errors.New(message.Error.Message)
		}
		return message.Result, nil
	}
}

func (l *Link) rpc(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if about, ok := operation.All[method]; ok {
		return l.instruct(ctx, about, method, raw)
	}
	var about struct {
		SessionID string `json:"session_id"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &about); err != nil {
			return nil, err
		}
	}
	switch method {
	case "nodes.list", "sessions.list", "permissions.list":
		return l.list(ctx, method, raw)
	case "sessions.subscribe":
		return l.subscribe(ctx, about.SessionID, raw)
	case "sessions.unsubscribe":
		return l.unsubscribe(ctx, about.SessionID, raw)
	case "sessions.set_title", "sessions.set_archived":
		s, err := l.ofSession(ctx, about.SessionID)
		if err != nil {
			return nil, err
		}
		return s.call(ctx, method, raw)
	case "node_record.sync":
		if own := l.node(l.ownName()); own != nil {
			return own.call(ctx, method, raw)
		}
		return map[string]any{"waiting": 0, "refused": "", "problem": ""}, nil
	}
	hub, err := l.connected()
	if err != nil {
		return nil, err
	}
	return hub.call(ctx, method, raw)
}

// permissions shows each request as its node signed it. One that a node did not
// sign is reported, never shown: approving it would approve something else.
func (l *Link) permissions(waiting []trust.Signed) (any, error) {
	registry := l.store.Registry()
	asked := map[string]askedPermission{}
	result := []map[string]any{}
	for _, signed := range waiting {
		var request map[string]any
		member, ok := registry.Active(signed.Signer)
		if !ok || member.Role != trust.RoleNode || signed.Open(trust.PurposePermission, &request) != nil {
			return nil, errors.New("届いた承認の依頼は、登録済みのノードが出したものと確認できません")
		}
		asked[fmt.Sprint(request["session_id"], ":", request["request_id"])] = askedPermission{node: member.Name, digest: signed.Digest()}
		result = append(result, request)
	}
	l.mu.Lock()
	l.asked = asked
	l.mu.Unlock()
	return map[string]any{"permissions": result}, nil
}

func (l *Link) instruct(ctx context.Context, about operation.Operation, method string, raw json.RawMessage) (any, error) {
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
	switch {
	case method == "permissions.respond":
		l.mu.Lock()
		asked, ok := l.asked[text("session_id")+":"+text("request_id")]
		l.mu.Unlock()
		if !ok {
			return nil, errors.New("この承認の依頼はもうありません")
		}
		name = asked.node
		params["request"], _ = json.Marshal(asked.digest)
	case about.Session:
		owner, err := l.ownerOf(ctx, text("session_id"))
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
		return nil, fmt.Errorf("ノード %s は登録されていません", name)
	}
	s := l.node(name)
	if s == nil {
		return nil, fmt.Errorf("ノード %s に接続できません", name)
	}
	s.mu.Lock()
	run := s.runs[name]
	s.mu.Unlock()
	data, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	signed, err := l.ownKey().SignInstruction(registry, node, run, method, data, !about.Open)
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
	if method == "sessions.create" {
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

// owner is empty for a session this side has not listed.
func (s *session) owner(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owners[id]
}
