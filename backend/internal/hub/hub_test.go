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
	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/memory"
	"github.com/minetake01/pi-nest/backend/internal/memoryrunner"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

type testHub struct {
	*testing.T
	hub      *Hub
	url      string
	keys     map[string]*trust.Key
	registry *trust.Registry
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
	keys := map[string]*trust.Key{}
	for _, name := range []string{"hub", "ui", "node-a", "node-b", "stranger"} {
		if keys[name], err = trust.NewKey(); err != nil {
			t.Fatal(err)
		}
	}
	_, codes, err := trust.NewCodes(keys["hub"].ID(), keys["ui"].ID())
	if err != nil {
		t.Fatal(err)
	}
	entry, err := trust.Found(keys["ui"], "ui", keys["hub"].ID(), codes)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := trust.ReadLog([]trust.Signed{entry})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"node-a", "node-b"} {
		entry, err := registry.SignAdd(keys["ui"], trust.Device{Key: keys[name].ID(), Role: trust.RoleNode, Name: name, SealKey: keys[name].SealID()})
		if err != nil {
			t.Fatal(err)
		}
		if registry, err = registry.Append(entry); err != nil {
			t.Fatal(err)
		}
	}
	devices, err := trust.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := devices.Pin("", registry); err != nil {
		t.Fatal(err)
	}
	hub, err := New(Options{
		DB: db, Blobs: blobs, Memory: memory.NewStore(blobs, db), Logger: func(string) {},
		Dir: dir, Key: keys["hub"], Devices: devices, SetupCode: trust.NewCode(),
		NodeRequestTimeout: 100 * time.Millisecond, HeartbeatInterval: time.Second, HeartbeatTimeout: time.Minute,
	}, NewTurns())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(hub.Handler())
	if server.TLS, err = keys["hub"].ServerTLS(); err != nil {
		t.Fatal(err)
	}
	server.StartTLS()
	t.Cleanup(func() { hub.Close(); server.Close(); _ = db.Close() })
	return &testHub{T: t, hub: hub, url: server.URL, keys: keys, registry: registry}
}

func (h *testHub) client(name string) *hubconn.Client {
	h.Helper()
	client, err := hubconn.Dial(h.keys[name], h.url, h.keys["hub"].ID())
	if err != nil {
		h.Fatal(err)
	}
	h.Cleanup(client.HTTP().CloseIdleConnections)
	return client
}

func (h *testHub) request(name, method, path string, body []byte) (int, string) {
	h.Helper()
	request, err := http.NewRequest(method, h.url+path, bytes.NewReader(body))
	if err != nil {
		h.Fatal(err)
	}
	response, err := h.client(name).HTTP().Do(request)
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

func (h *testHub) connect(name string) *peer {
	h.Helper()
	ws, err := h.client(name).WebSocket(context.Background())
	if err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() { _ = ws.Close() })
	return &peer{T: h.T, ws: ws}
}

func (h *testHub) node(id string) *peer {
	h.Helper()
	node := h.connect(id)
	if answer := node.call("node.register", map[string]any{"node_id": id, "host_os": "linux", "run": "run", "epoch": 1, "projects": []any{}}); answer["error"] != nil {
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

func (h *testHub) instruction(signer, node, method, params string) any {
	h.Helper()
	member, _ := h.registry.Node(node)
	signed, err := h.keys[signer].SignInstruction(h.registry, member, "run", method, json.RawMessage(params), false)
	if err != nil {
		h.Fatal(err)
	}
	return map[string]any{"instruction": signed}
}

func (h *testHub) signedAnswer(node string, request map[string]any, result any) any {
	h.Helper()
	var instruction trust.Signed
	data, _ := json.Marshal(request["params"].(map[string]any)["instruction"])
	if err := json.Unmarshal(data, &instruction); err != nil {
		h.Fatal(err)
	}
	answer, err := h.keys[node].SignAnswer(instruction, result, nil)
	if err != nil {
		h.Fatal(err)
	}
	return answer
}

func (h *testHub) session(id, node string) {
	h.Helper()
	if _, err := h.hub.DB.EnsureSession(context.Background(), domain.Session{SessionID: id, NodeID: node, CreatedAt: domain.Now()}); err != nil {
		h.Fatal(err)
	}
}

func TestOnlyTheRightDeviceReachesARoute(t *testing.T) {
	h := startHub(t)
	for _, test := range []struct {
		name, method, path string
		body               []byte
		want               int
	}{
		{"stranger", "GET", "/healthz", nil, 200},
		{"stranger", "GET", "/api/sessions", nil, 401},
		{"stranger", "GET", "/api/devices", nil, 401},
		{"ui", "GET", "/api/sessions", nil, 200},
		{"ui", "POST", "/api/events", []byte("{}"), 403},
		{"node-a", "PUT", "/api/definitions", []byte("{}"), 403},
		{"node-a", "POST", "/api/devices", []byte("{}"), 403},
		{"node-b", "POST", "/api/events", event("e1", "s", "node-a", "hi"), 400},
		{"node-a", "POST", "/api/events", event("e1", "s", "node-a", "hi"), 201},
		{"node-a", "POST", "/api/events", event("e1", "s", "node-a", "hi"), 409},
		{"node-b", "POST", "/api/events", event("e2", "s", "node-b", "hi"), 409},
	} {
		if got, body := h.request(test.name, test.method, test.path, test.body); got != test.want {
			t.Errorf("%s %s as %q = %d %s, want %d", test.method, test.path, test.name, got, body, test.want)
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

func TestOnlyTheGUIChangesAMemory(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	runner, err := memoryrunner.New(memoryrunner.Config{Dir: t.TempDir(), DB: h.hub.DB, Memory: h.hub.Memory})
	if err != nil {
		t.Fatal(err)
	}
	h.hub.Runner = runner
	if status, body := h.request("node-a", "POST", "/api/events", event("e1", "s", "node-a", "Use tabs")); status != 201 {
		t.Fatal(body)
	}
	draft, err := h.hub.Memory.Draft(ctx, domain.GlobalScope, "Use tabs", []domain.Evidence{{EventID: "e1", Quote: "tabs"}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := h.hub.Memory.Save(ctx, draft, nil, "run")
	if err != nil {
		t.Fatal(err)
	}
	ui, node := h.connect("ui"), h.node("node-a")
	params := map[string]any{"scope": "global", "id": id, "content": "Use tabs in Go"}
	if answer := node.call("memory.edit", params); answer["error"] == nil {
		t.Fatalf("a node edited a memory: %v", answer)
	}
	if answer := ui.call("memory.edit", params); answer["error"] != nil {
		t.Fatal(answer)
	}
	_, found := h.request("node-a", "POST", "/api/harness-tools", []byte(`{"name":"memory_search","args":{"query":"tabs"}}`))
	if !strings.Contains(found, "Use tabs in Go") || !strings.Contains(found, `"edited_by_user":true`) {
		t.Fatalf("found = %s", found)
	}
	for _, step := range []struct {
		method string
		shown  bool
	}{{"memory.delete", false}, {"memory.restore", true}, {"memory.erase", false}} {
		if answer := ui.call(step.method, params); answer["error"] != nil {
			t.Fatalf("%s: %v", step.method, answer)
		}
		_, found := h.request("ui", "POST", "/api/harness-tools", []byte(`{"name":"memory_search","args":{"query":"tabs"}}`))
		if strings.Contains(found, id) != step.shown {
			t.Fatalf("after %s: %s", step.method, found)
		}
	}
	if _, listed := h.request("ui", "GET", "/api/memory", nil); strings.Contains(listed, id) {
		t.Fatalf("an erased memory is still listed: %s", listed)
	}
	if answer := ui.call("memory.erase", params); answer["error"] == nil {
		t.Fatal("erased a memory that does not exist")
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
	if _, got := h.request("ui", "GET", path, nil); got != string(data) {
		t.Errorf("read back %q", got)
	}
	if got, _ := h.request("node-a", "PUT", "/api/blobs/snapshots%2Fv2%2Fx", data); got != 403 {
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
	prompt := func() any { return h.instruction("ui", "node-a", "agent.session_prompt", `{"session_id":"s"}`) }
	running := first.start("nodes.instruct", prompt())
	request := node.method("agent.instruct")
	if got := code(second.call("nodes.instruct", prompt())); got != float64(domain.RPCWriterLockConflict) {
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
	node.reply(request, h.signedAnswer("node-a", request, map[string]any{"stop_reason": "end_turn"}))
	if answer := first.answer(running); answer["error"] != nil {
		t.Fatal(answer)
	}
	if !h.hub.turns.Idle() || len(h.hub.turns.waiting()) != 0 {
		t.Fatal("the ended turn still holds the session")
	}
}

func TestATurnTheNodeBeganHoldsTheSessionUntilItSettles(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node, ui := h.node("node-a"), h.connect("ui")
	prompt := func() any { return h.instruction("ui", "node-a", "agent.session_prompt", `{"session_id":"s"}`) }
	tell := func(method string, params map[string]any) {
		t.Helper()
		params["session_id"] = "s"
		if err := node.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		// What the node sends is handled in order, so this answer comes after.
		node.call("node.heartbeat", map[string]any{"node_id": "node-a", "epoch": 1})
	}
	// It can begin before the answer to the last prompt arrives.
	running := ui.start("nodes.instruct", prompt())
	request := node.method("agent.instruct")
	tell("session.turn_settled", map[string]any{"stop_reason": "end_turn"})
	tell("session.turn_started", map[string]any{})
	node.reply(request, h.signedAnswer("node-a", request, map[string]any{"stop_reason": "end_turn"}))
	ui.answer(running)
	if h.hub.turns.status("s") != "active" || h.hub.turns.Idle() {
		t.Fatal("the node's turn ended with the prompt's")
	}
	if got := code(ui.call("nodes.instruct", prompt())); got != float64(domain.RPCWriterLockConflict) {
		t.Fatalf("prompt during the node's turn = %v", got)
	}
	ui.call("sessions.subscribe", map[string]any{"session_id": "s"})
	tell("session.turn_settled", map[string]any{"error": "no credit"})
	if settled := ui.method("session.turn_settled"); settled["params"].(map[string]any)["error"] != "no credit" || !h.hub.turns.Idle() {
		t.Fatalf("settled = %v", settled)
	}

	tell("session.turn_started", map[string]any{})
	_ = node.ws.Close()
	for deadline := time.Now().Add(3 * time.Second); !h.hub.turns.Idle(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the lost node still holds the session")
		}
	}
}

func TestAnArchivedSessionStaysReadableAndComesBackWhenContinued(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	if status, body := h.request("node-a", "POST", "/api/events", event("e1", "s", "node-a", "Fix the login")); status != 201 {
		t.Fatalf("status = %d: %s", status, body)
	}
	node, ui := h.node("node-a"), h.connect("ui")
	archived := func() any {
		listed := ui.call("sessions.list", map[string]any{})["result"].(map[string]any)["sessions"].([]any)
		return listed[0].(map[string]any)["archived"]
	}
	set := func(id string, value bool) map[string]any {
		return ui.call("sessions.set_archived", map[string]any{"session_id": id, "archived": value})
	}
	for _, value := range []bool{true, true, false, false, true} {
		if answer := set("s", value); answer["error"] != nil || archived() != value {
			t.Fatalf("archived = %v after %v, want %v", archived(), answer, value)
		}
	}
	if got := code(set("none", true)); got != float64(domain.RPCSessionNotFound) {
		t.Fatalf("an unknown session = %v", got)
	}
	if _, body := h.request("ui", "GET", "/api/events/search?q=login", nil); !bytes.Contains([]byte(body), []byte("e1")) {
		t.Fatalf("search = %s", body)
	}
	running := ui.start("nodes.instruct", h.instruction("ui", "node-a", "agent.session_prompt", `{"session_id":"s"}`))
	request := node.method("agent.instruct")
	if archived() != false {
		t.Fatal("the continued session is still archived")
	}
	set("s", true)
	node.reply(request, h.signedAnswer("node-a", request, map[string]any{"stop_reason": "end_turn"}))
	ui.answer(running)
	if archived() != true {
		t.Fatal("a session archived during its turn came back when the turn ended")
	}
}

func TestALostNodeEndsWhatWasWaitingForIt(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node, ui := h.node("node-a"), h.connect("ui")
	running := ui.start("nodes.instruct", h.instruction("ui", "node-a", "agent.session_prompt", `{"session_id":"s"}`))
	node.method("agent.instruct")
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
	if got := code(h.connect("node-a").call("node.register", map[string]any{"node_id": "node-a", "host_os": "linux", "run": "run", "epoch": 0, "projects": []any{}})); got != float64(domain.RPCNodeConflict) {
		t.Fatalf("stale registration = %v", got)
	}
	_ = a.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "session.permission_requested", "params": map[string]any{"session_id": "of-b", "request_id": "forged"}})
	a.call("node.heartbeat", map[string]any{"node_id": "node-a", "epoch": 1})
	if len(h.hub.turns.waiting()) != 0 {
		t.Fatal("a node asked for approval in another node's session")
	}
}

func TestAnAccessTokenOnlyReadsAndCanBeWithdrawn(t *testing.T) {
	h := startHub(t)
	server := httptest.NewServer(h.hub.ToolsHandler())
	defer server.Close()
	ui := h.connect("ui")
	created := ui.call("tokens.create", map[string]any{"name": "editor", "days": 30})
	token := created["result"].(map[string]any)["token"].(string)
	status := func(method, path, token string) int {
		request, _ := http.NewRequest(method, server.URL+path, bytes.NewReader([]byte("{}")))
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}
	for _, test := range []struct {
		method, path, token string
		want                int
	}{
		{"GET", "/api/sessions", token, 200},
		{"GET", "/api/sessions", token + "x", 401},
		{"POST", "/api/events", token, 403},
		{"POST", "/api/projects", token, 403},
		{"GET", "/api/definitions", token, 403},
		{"GET", "/api/devices", token, 403},
		{"GET", "/ws", token, 404},
		{"GET", "/api/setup", token, 404},
	} {
		if got := status(test.method, test.path, test.token); got != test.want {
			t.Errorf("%s %s = %d, want %d", test.method, test.path, got, test.want)
		}
	}
	listed := ui.call("tokens.list", map[string]any{})["result"].(map[string]any)["tokens"].([]any)
	if text, _ := json.Marshal(listed); bytes.Contains(text, []byte(token)) {
		t.Error("the list shows the token")
	}
	ui.call("tokens.revoke", map[string]any{"id": listed[0].(map[string]any)["id"]})
	if got := status("GET", "/api/sessions", token); got != 401 {
		t.Errorf("a revoked token = %d", got)
	}
}

func TestARevokedDeviceIsCutOffAtOnce(t *testing.T) {
	h := startHub(t)
	node := h.node("node-a")
	entry, err := h.registry.SignRevoke(h.keys["ui"], []string{h.keys["node-a"].ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.client("ui").AddEntry(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	_ = node.ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := node.ws.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, 4003) {
				t.Fatalf("closed by %v", err)
			}
			break
		}
	}
	if got, _ := h.request("node-a", "GET", "/api/sessions", nil); got != 401 {
		t.Fatalf("status = %d", got)
	}
}
