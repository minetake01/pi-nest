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

	"github.com/minetake01/pod-harness/backend/internal/blob"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/hubclient"
	"github.com/minetake01/pod-harness/backend/internal/memory"
	"github.com/minetake01/pod-harness/backend/internal/memoryrunner"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
	"github.com/minetake01/pod-harness/backend/internal/trust"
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
	db, err := recorddb.Open(context.Background(), filepath.Join(dir, "hub.sqlite"))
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
		Dir: dir, Key: keys["hub"], Activity: NewActivity(), Devices: devices, SetupCode: trust.NewCode(),
		HeartbeatInterval: time.Second, HeartbeatTimeout: time.Minute,
	})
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

func (h *testHub) client(name string) *hubclient.Client {
	h.Helper()
	client, err := hubclient.Dial(h.keys[name], h.url, h.keys["hub"].ID())
	if err != nil {
		h.Fatal(err)
	}
	h.Cleanup(client.CloseIdle)
	return client
}

func (h *testHub) request(name, method, path string, body []byte) (int, string) {
	h.Helper()
	request, err := http.NewRequest(method, h.url+path, bytes.NewReader(body))
	if err != nil {
		h.Fatal(err)
	}
	config, err := h.keys[name].ClientTLS(h.keys["hub"].ID())
	if err != nil {
		h.Fatal(err)
	}
	plain := &http.Client{Transport: &http.Transport{TLSClientConfig: config}}
	defer plain.CloseIdleConnections()
	response, err := plain.Do(request)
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
	if answer := node.call("node.register", map[string]any{"node_id": id, "host_os": "linux", "run": "run", "epoch": 1, "projects": []any{}, "addresses": []any{}}); answer["error"] != nil {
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

func (p *peer) tell(method string, params any) {
	p.Helper()
	if err := p.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": method, "params": params}); err != nil {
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
	if status, _ := h.request("node-a", "PUT", "/api/blobs/memory%2Fv1%2Fscopes%2Fglobal%2Fstate.json", []byte("{}")); status != 404 {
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
	if !strings.Contains(found, "Use tabs in Go") || !strings.Contains(found, `"edited_by_user":true`) || !strings.Contains(found, "check the current state") {
		t.Fatalf("found = %s", found)
	}
	if _, got := h.request("node-a", "POST", "/api/harness-tools", []byte(`{"name":"memory_get","args":{"id":"`+id+`"}}`)); !strings.Contains(got, "the content counts") {
		t.Fatalf("got = %s", got)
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

func TestAMemoryAddedInASessionIsNotOfferedToThatSession(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	for _, said := range []struct{ eventID, session, text, quote string }{
		{"e1", "s-own", "Use tabs, never spaces", "tabs"},
		{"e2", "s-other", "Build for arm64", "arm64"},
	} {
		if status, body := h.request("node-a", "POST", "/api/events", event(said.eventID, said.session, "node-a", said.text)); status != 201 {
			t.Fatal(body)
		}
		draft, err := h.hub.Memory.Draft(ctx, domain.GlobalScope, said.text, []domain.Evidence{{EventID: said.eventID, Quote: said.quote}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.hub.Memory.Save(ctx, draft, nil, "run"); err != nil {
			t.Fatal(err)
		}
	}
	search := func(more string) string {
		status, found := h.request("node-a", "GET", "/api/memory/search?q=Use+tabs+never+spaces+Build+for+arm64&limit="+more, nil)
		// The Session Monitor reads this, and has no use for notes to an agent.
		if status != 200 || strings.Contains(found, `"note"`) {
			t.Fatalf("%d: %s", status, found)
		}
		return found
	}
	for more, want := range map[string][2]bool{
		"10":                            {true, true},
		"10&exclude_session_id=s-own":   {false, true},
		"10&exclude_session_id=s-other": {true, false},
		"1&exclude_session_id=s-own":    {false, true},
	} {
		if found := search(more); strings.Contains(found, "Use tabs") != want[0] || strings.Contains(found, "Build for arm64") != want[1] {
			t.Errorf("limit=%s found %s", more, found)
		}
	}
}

func TestASessionTellsWhatItHadToDoWithMemory(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	runner, err := memoryrunner.New(memoryrunner.Config{Dir: t.TempDir(), DB: h.hub.DB, Memory: h.hub.Memory})
	if err != nil {
		t.Fatal(err)
	}
	h.hub.Runner = runner
	add := func(id, session, actor, kind string, payload map[string]any) {
		t.Helper()
		data, _ := json.Marshal(map[string]any{
			"event_id": id, "session_id": session, "parent_session_id": nil, "ts": "2026-01-01T00:00:00Z", "actor": actor, "kind": kind, "payload": payload,
			"meta": map[string]any{"node_id": "node-a", "host_os": "linux", "project_id": nil, "git_head": nil},
		})
		if status, body := h.request("node-a", "POST", "/api/events", data); status != 201 {
			t.Fatal(body)
		}
	}
	save := func(text, eventID string, replaces ...string) string {
		t.Helper()
		draft, err := h.hub.Memory.Draft(ctx, domain.GlobalScope, text, []domain.Evidence{{EventID: eventID, Quote: "tabs"}})
		if err != nil {
			t.Fatal(err)
		}
		id, err := h.hub.Memory.Save(ctx, draft, replaces, "run")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	user := func(id, session, text string) {
		t.Helper()
		add(id, session, "user", "user_message", map[string]any{"text": text})
	}
	user("o1", "other", "tabs please")
	other, unused := save("Maybe tabs", "o1"), save("Wide tabs", "o1")
	user("e1", "s", "tabs, always")
	add("n1", "s", "monitor", "session_monitor_note", map[string]any{
		"phase": "initial", "model_type": "llm", "model": "m", "content": "note", "unit_ids": []string{other}, "duration_ms": 1,
	})
	add("c1", "s", "agent", "tool_call", map[string]any{"tool_call_id": "c", "name": "memory_get", "kind": "other"})
	add("r1", "s", "agent", "tool_result", map[string]any{"tool_call_id": "c", "name": "memory_get", "status": "completed", "text": `{"unit":{"id":"` + other + `"}}`})
	add("r2", "s", "agent", "tool_result", map[string]any{"tool_call_id": "d", "name": "read", "status": "completed", "text": `{"id":"` + unused + `"}`})
	user("e2", "s", "commit")
	user("e3", "s", "and more")
	learned := save("Always tabs", "e1", other)
	forgotten := save("Only tabs", "e1")
	if err := h.hub.Memory.Delete(ctx, domain.GlobalScope, forgotten); err != nil {
		t.Fatal(err)
	}
	if _, err := h.hub.DB.SetCursor(ctx, memoryrunner.CursorName, "e2", nil); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.MemoryRun{
		{RunID: "failed", Status: "failed", FromSeq: 1, ToSeq: 99, LeftOut: []domain.LeftOut{{EventID: "e2", Reason: "of a failed run"}}},
		{RunID: "done", Status: "completed", FromSeq: 1, ToSeq: 99, LeftOut: []domain.LeftOut{{EventID: "e2", Reason: "only an instruction"}, {EventID: "o1", Reason: "elsewhere"}}},
	} {
		if err := h.hub.DB.AppendMemoryRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}

	status, body := h.request("ui", "GET", "/api/memory/sessions/s", nil)
	var got sessionMemory
	if err := json.Unmarshal([]byte(body), &got); err != nil || status != 200 || len(got.Messages) != 3 {
		t.Fatalf("%d %v: %s", status, err, body)
	}
	for index, want := range []string{
		fmt.Sprint("e1", true, []string{}, []string{learned, forgotten}, []string{other}, []string{other}),
		fmt.Sprint("e2", true, []string{"only an instruction"}, []string{}, []string{}, []string{}),
		fmt.Sprint("e3", false, []string{}, []string{}, []string{}, []string{}),
	} {
		if m := got.Messages[index]; fmt.Sprint(m.EventID, m.Done, m.LeftOut, m.Learned, m.Given, m.LookedUp) != want {
			t.Errorf("message %d = %+v, want %s", index, m, want)
		}
	}
	units := map[string]sessionUnit{}
	for _, unit := range got.Units {
		units[unit.ID] = unit
	}
	if len(units) != 3 || !units[forgotten].Deleted || units[other].SupersededBy == nil || fmt.Sprint(units[learned].Replaces) != fmt.Sprint([]string{other}) {
		t.Errorf("units = %+v", got.Units)
	}
	if status, body := h.request("ui", "GET", "/api/memory/sessions/none", nil); status != 200 || !strings.Contains(body, `"messages":[]`) {
		t.Errorf("a session without messages = %d %s", status, body)
	}
}

func TestAMovedSessionTakesItsMemoriesAlong(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	runner, err := memoryrunner.New(memoryrunner.Config{Dir: t.TempDir(), DB: h.hub.DB, Memory: h.hub.Memory})
	if err != nil {
		t.Fatal(err)
	}
	h.hub.Runner = runner
	from, err := h.hub.DB.CreateProject(ctx, "from", nil)
	if err != nil {
		t.Fatal(err)
	}
	h.session("s", "node-a")
	h.session("other", "node-a")
	for id, session := range map[string]string{"e1": "s", "e2": "s", "o1": "other"} {
		if status, body := h.request("node-a", "POST", "/api/events", event(id, session, "node-a", "tabs")); status != 201 {
			t.Fatal(body)
		}
	}
	scope := domain.ProjectScope(from.ProjectID)
	save := func(text string, events ...string) string {
		t.Helper()
		sources := []domain.Evidence{}
		for _, id := range events {
			sources = append(sources, domain.Evidence{EventID: id, Quote: "tabs"})
		}
		draft, err := h.hub.Memory.Draft(ctx, scope, text, sources)
		if err != nil {
			t.Fatal(err)
		}
		id, err := h.hub.Memory.Save(ctx, draft, nil, "run")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	own, shared := save("Own", "e1"), save("Shared", "e2", "o1")
	save("Foreign", "o1")

	ui := h.connect("ui")
	found := fmt.Sprint(ui.call("memory.movable", map[string]any{"session_id": "s"})["result"])
	if !strings.Contains(found, own) || !strings.Contains(found, shared) || strings.Contains(found, "Foreign") || strings.Count(found, "shared:true") != 1 {
		t.Errorf("movable = %s", found)
	}

	to, folder := "01a2a251-0000-70d0-840c-000000000001", "/right"
	move := map[string]any{"scope": scope, "to": domain.ProjectScope(to), "ids": []string{own}}
	if answer := ui.call("memory.move", move); fmt.Sprint(answer["result"]) != "map[wait:project]" {
		t.Errorf("before the project is known: %v", answer)
	}
	node := h.client("node-a")
	if err := node.EnsureProject(ctx, domain.Project{ProjectID: to, Name: "to", Aliases: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := node.PutSession(ctx, domain.Session{SessionID: "s", ProjectID: &to, Cwd: &folder, CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	if session, err := h.hub.DB.Session(ctx, "s"); err != nil || *session.ProjectID != to || *session.Cwd != folder {
		t.Errorf("session = %+v, %v", session, err)
	}
	if answer := ui.call("memory.move", move); fmt.Sprint(answer["result"]) != "map[wait:]" {
		t.Errorf("move = %v", answer)
	}
	if unit, err := h.hub.Memory.Unit(ctx, []string{domain.ProjectScope(to)}, own); err != nil || unit == nil {
		t.Errorf("moved = %+v, %v", unit, err)
	}
	if unit, err := h.hub.Memory.Unit(ctx, []string{scope}, shared); err != nil || unit == nil {
		t.Errorf("left = %+v, %v", unit, err)
	}
}

func TestACutEventTextSaysSo(t *testing.T) {
	h := startHub(t)
	for id, text := range map[string]string{"whole": strings.Repeat("あ", 2000), "long": strings.Repeat("あ", 2005)} {
		if status, body := h.request("node-a", "POST", "/api/events", event(id, "s-"+id, "node-a", text)); status != 201 {
			t.Fatal(body)
		}
		for _, call := range []string{
			`{"name":"session_read","args":{"session_id":"s-` + id + `"}}`,
			`{"name":"session_search","args":{"query":"あああ","session_id":"s-` + id + `"}}`,
			`{"name":"session_context","args":{"event_id":"` + id + `"}}`,
		} {
			status, got := h.request("node-a", "POST", "/api/harness-tools", []byte(call))
			cut := strings.Contains(got, `"cut_characters":5`) && strings.Contains(got, "event_get returns the complete text")
			if status != 200 || !strings.Contains(got, `"event_id":"`+id+`"`) || cut != (id == "long") || strings.Contains(got, `"note"`) != cut {
				t.Errorf("%s = %d %s", call, status, got)
			}
		}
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
}

func TestASubscriberGetsEveryEventOnceAndInOrder(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	add := func(index int) {
		value, _ := domain.Decode(event(fmt.Sprint("e", index), "s", "node-a", "hi"))
		said, err := domain.ParseEvent(value)
		if err == nil {
			err = h.hub.record.Append(ctx, said, "node-a")
		}
		if err != nil {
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
		message := ui.method("session.event")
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
	ui.call("hello", map[string]any{})
	if status, body := h.request("node-a", "POST", "/api/events", event("e1", "s", "node-a", "Fix the login")); status != 201 {
		t.Fatalf("status = %d: %s", status, body)
	}
	ui.method("sessions.changed")
	listed := ui.call("sessions.list", map[string]any{})["result"].(map[string]any)["sessions"].([]any)
	if title := listed[0].(map[string]any)["title"]; title != "Fix the login" {
		t.Fatalf("title = %v", title)
	}
}

func TestAnArchivedSessionStaysReadable(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	if status, body := h.request("node-a", "POST", "/api/events", event("e1", "s", "node-a", "Fix the login")); status != 201 {
		t.Fatalf("status = %d: %s", status, body)
	}
	ui := h.connect("ui")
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
}

func TestANodeActsOnlyForItself(t *testing.T) {
	h := startHub(t)
	h.session("of-b", "node-b")
	a := h.node("node-a")
	h.node("node-b")
	if got := code(a.call("node.heartbeat", map[string]any{"node_id": "node-b", "epoch": 1})); got != float64(domain.RPCForbidden) {
		t.Fatalf("heartbeat = %v", got)
	}
	if got := code(h.connect("node-a").call("node.register", map[string]any{"node_id": "node-a", "host_os": "linux", "run": "run", "epoch": 0, "projects": []any{}, "addresses": []any{}})); got != float64(domain.RPCNodeConflict) {
		t.Fatalf("stale registration = %v", got)
	}
	a.tell("session.turn_started", map[string]any{"session_id": "of-b"})
	a.call("node.heartbeat", map[string]any{"node_id": "node-a", "epoch": 1})
	if !h.hub.Activity.Idle() {
		t.Fatal("a node told of a turn in another node's session")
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
