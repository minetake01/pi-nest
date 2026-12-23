package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/memory"
)

type testHub struct {
	*testing.T
	hub *Hub
	url string
}

func startHub(t *testing.T) *testHub {
	t.Helper()
	dir := t.TempDir()
	db, err := hubdb.Open(context.Background(), filepath.Join(dir, "hub.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := blob.NewLocal(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	hub, err := New(Options{
		DB: db, Blobs: blobs, Memory: memory.NewStore(blobs, db), Logger: func(string) {},
		Tokens: []Token{
			{Token: "ui", Subject: "ui", Scopes: []string{scopeUI}},
			{Token: "read", Subject: "read", Scopes: []string{scopeRead}},
			{Token: "node-a", Subject: "a", Scopes: []string{scopeNode}, NodeID: "node-a"},
			{Token: "node-b", Subject: "b", Scopes: []string{scopeNode}, NodeID: "node-b"},
		},
		NodeRequestTimeout: 100 * time.Millisecond, HeartbeatInterval: time.Second, HeartbeatTimeout: time.Minute,
	}, NewTurns())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(hub.Handler())
	t.Cleanup(func() { hub.Close(); server.Close(); _ = db.Close() })
	return &testHub{T: t, hub: hub, url: server.URL}
}

func (h *testHub) request(token, method, path string, body []byte) (int, string) {
	h.Helper()
	request, err := http.NewRequest(method, h.url+path, bytes.NewReader(body))
	if err != nil {
		h.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		h.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(data)
}

func event(id, session, node, text string) []byte {
	data, _ := json.Marshal(map[string]any{
		"event_id": id, "session_id": session, "parent_session_id": nil, "ts": "2026-01-01T00:00:00Z",
		"actor": "user", "kind": "user_message", "payload": map[string]any{"text": text},
		"meta": map[string]any{"node_id": node, "host_os": "linux", "project_id": nil, "git_head": nil},
	})
	return data
}

type peer struct {
	*testing.T
	ws   *websocket.Conn
	seen []map[string]any
	id   int
}

func (h *testHub) connect(token string) *peer {
	h.Helper()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(h.url, "http")+"/ws", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() { _ = ws.Close() })
	return &peer{T: h.T, ws: ws}
}

func (h *testHub) node(id string) *peer {
	h.Helper()
	node := h.connect(id)
	if answer := node.call("node.register", map[string]any{"node_id": id, "host_os": "linux", "epoch": 1, "projects": []any{}}); answer["error"] != nil {
		h.Fatal(answer)
	}
	return node
}

func (p *peer) next(match func(map[string]any) bool) map[string]any {
	p.Helper()
	for index, message := range p.seen {
		if match(message) {
			p.seen = append(p.seen[:index:index], p.seen[index+1:]...)
			return message
		}
	}
	for {
		_ = p.ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		var message map[string]any
		if err := p.ws.ReadJSON(&message); err != nil {
			p.Fatalf("no matching message: %v (seen %v)", err, p.seen)
		}
		if match(message) {
			return message
		}
		p.seen = append(p.seen, message)
	}
}

func (p *peer) method(name string) map[string]any {
	p.Helper()
	return p.next(func(message map[string]any) bool { return message["method"] == name })
}

func (p *peer) start(method string, params any) int {
	p.Helper()
	p.id++
	if err := p.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": p.id, "method": method, "params": params}); err != nil {
		p.Fatal(err)
	}
	return p.id
}

func (p *peer) answer(id int) map[string]any {
	p.Helper()
	return p.next(func(message map[string]any) bool { return message["method"] == nil && message["id"] == float64(id) })
}

func (p *peer) call(method string, params any) map[string]any {
	p.Helper()
	return p.answer(p.start(method, params))
}

func (p *peer) reply(request map[string]any, result any) {
	p.Helper()
	if err := p.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result}); err != nil {
		p.Fatal(err)
	}
}

func code(message map[string]any) any {
	failure, _ := message["error"].(map[string]any)
	return failure["code"]
}

func (h *testHub) session(id, node string) {
	h.Helper()
	if _, err := h.hub.DB.EnsureSession(context.Background(), domain.Session{SessionID: id, NodeID: node, CreatedAt: domain.Now()}); err != nil {
		h.Fatal(err)
	}
}

func TestOnlyTheRightCredentialReachesARoute(t *testing.T) {
	h := startHub(t)
	for _, test := range []struct {
		token, method, path string
		body                []byte
		want                int
	}{
		{"", "GET", "/healthz", nil, 200},
		{"", "GET", "/api/sessions", nil, 401},
		{"wrong", "GET", "/api/sessions", nil, 401},
		{"read", "POST", "/api/events", []byte("{}"), 403},
		{"node-a", "PUT", "/api/definitions/skills/x", []byte("{}"), 403},
		{"node-b", "POST", "/api/events", event("e1", "s", "node-a", "hi"), 400},
		{"node-a", "POST", "/api/events", event("e1", "s", "node-a", "hi"), 201},
		{"node-a", "POST", "/api/events", event("e1", "s", "node-a", "hi"), 409},
		{"node-b", "POST", "/api/events", event("e2", "s", "node-b", "hi"), 409},
	} {
		if got, body := h.request(test.token, test.method, test.path, test.body); got != test.want {
			t.Errorf("%s %s as %q = %d %s, want %d", test.method, test.path, test.token, got, body, test.want)
		}
	}
}

func TestMemoryCannotBeWrittenOverTheNetwork(t *testing.T) {
	h := startHub(t)
	if status, _ := h.request("node-a", "POST", "/api/harness-tools", []byte(`{"name":"memory_apply_patch","args":{}}`)); status != 400 {
		t.Fatalf("status = %d", status)
	}
	if status, _ := h.request("node-a", "PUT", "/api/blobs/memory%2Fv1%2Fscopes%2Fglobal%2Fstate.json", []byte("{}")); status != 403 {
		t.Fatalf("blob status = %d", status)
	}
}

func TestASnapshotIsWrittenOnce(t *testing.T) {
	h := startHub(t)
	data := []byte(`{"messages":[]}`)
	sum := sha256.Sum256(data)
	path := "/api/snapshots/" + hex.EncodeToString(sum[:])
	for _, test := range []struct {
		method string
		body   []byte
		want   int
	}{{"PUT", data, 201}, {"PUT", data, 200}, {"PUT", []byte("other"), 400}, {"GET", nil, 200}, {"DELETE", nil, 405}} {
		if got, _ := h.request("node-a", test.method, path, test.body); got != test.want {
			t.Errorf("%s = %d, want %d", test.method, got, test.want)
		}
	}
	if got, _ := h.request("node-a", "PUT", "/api/blobs/snapshots%2Fv1%2Fx", data); got != 403 {
		t.Errorf("a snapshot was reachable as a blob: %d", got)
	}
}

func TestASubscriberGetsEveryEventOnceAndInOrder(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	add := func(index int) {
		value, _ := domain.Decode(event(fmt.Sprint("e", index), "s", "node-a", "hi"))
		if _, err := h.hub.appendEvent(ctx, value, "", nil); err != nil {
			t.Error(err)
		}
	}
	const before, during = 520, 200
	for index := range before {
		add(index)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for index := range during {
			add(before + index)
		}
	}()
	ui := h.connect("ui")
	ui.call("sessions.subscribe", map[string]any{"session_id": "s", "after_event_id": "e9"})
	for index := 10; index < before+during; index++ {
		message := ui.method("hub.event")
		got := message["params"].(map[string]any)["event"].(map[string]any)["event_id"]
		if got != fmt.Sprint("e", index) {
			t.Fatalf("event %d = %v", index, got)
		}
	}
	<-done
}

func TestTheFirstMessageAnnouncesTheNameItGivesTheSession(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	ui := h.connect("ui")
	ui.call("hub.hello", map[string]any{})
	if status, body := h.request("node-a", "POST", "/api/events", event("e1", "s", "node-a", "Fix the login")); status != 201 {
		t.Fatalf("status = %d: %s", status, body)
	}
	ui.method("hub.sessions_changed")
	listed := ui.call("sessions.list", map[string]any{})["result"].(map[string]any)["sessions"].([]any)
	if title := listed[0].(map[string]any)["title"]; title != "Fix the login" {
		t.Fatalf("title = %v", title)
	}
}

func TestASessionHasOneTurnAtATimeAndItMayOutlastTheTimeout(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node, first, second := h.node("node-a"), h.connect("ui"), h.connect("ui")
	prompt := map[string]any{"session_id": "s", "blocks": []any{map[string]any{"type": "text", "text": "go"}}}
	running := first.start("sessions.prompt", prompt)
	request := node.method("agent.session_prompt")
	if got := code(second.call("sessions.prompt", prompt)); got != float64(domain.RPCWriterLockConflict) {
		t.Fatalf("second prompt = %v", got)
	}
	if h.hub.turns.Idle() {
		t.Fatal("the Hub looks idle during a turn")
	}
	if err := node.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "session.permission_requested", "params": map[string]any{"session_id": "s", "request_id": "r"}}); err != nil {
		t.Fatal(err)
	}
	first.method("session.permission_requested")
	time.Sleep(200 * time.Millisecond)
	node.reply(request, map[string]any{"stop_reason": "end_turn"})
	if answer := first.answer(running); answer["error"] != nil {
		t.Fatal(answer)
	}
	if !h.hub.turns.Idle() || len(h.hub.turns.waiting()) != 0 {
		t.Fatal("the ended turn still holds the session")
	}
}

func TestALostNodeEndsWhatWasWaitingForIt(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node, ui := h.node("node-a"), h.connect("ui")
	running := ui.start("sessions.prompt", map[string]any{"session_id": "s", "blocks": []any{map[string]any{"type": "text", "text": "go"}}})
	node.method("agent.session_prompt")
	_ = node.ws.Close()
	if got := code(ui.answer(running)); got != float64(domain.RPCNodeOffline) {
		t.Fatalf("answer = %v", got)
	}
	if !h.hub.turns.Idle() {
		t.Fatal("the session stayed busy")
	}
}

func TestANodeActsOnlyForItself(t *testing.T) {
	h := startHub(t)
	h.session("of-b", "node-b")
	a := h.node("node-a")
	h.node("node-b")
	if got := code(a.call("node.heartbeat", map[string]any{"node_id": "node-b", "epoch": 1})); got != float64(domain.RPCForbidden) {
		t.Fatalf("heartbeat = %v", got)
	}
	if got := code(h.connect("node-a").call("node.register", map[string]any{"node_id": "node-a", "host_os": "linux", "epoch": 0, "projects": []any{}})); got != float64(domain.RPCNodeConflict) {
		t.Fatalf("stale registration = %v", got)
	}
	_ = a.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "session.permission_requested", "params": map[string]any{"session_id": "of-b", "request_id": "forged"}})
	a.call("node.heartbeat", map[string]any{"node_id": "node-a", "epoch": 1})
	if len(h.hub.turns.waiting()) != 0 {
		t.Fatal("a node asked for approval in another node's session")
	}
}
