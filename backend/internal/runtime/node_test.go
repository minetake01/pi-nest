package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/conn"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/project"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const testModel = "direct:openai-compatible/gpt-test"

// newNode is a node without a Hub, whose only model answers at modelURL.
func newNode(t *testing.T, modelURL string) *Runtime {
	t.Helper()
	dir := t.TempDir()
	rt := New(config.Config{
		NodeID: "node-1", HostOS: domain.HostOS(runtime.GOOS), StateDir: dir,
		ApprovalMode: approval.ModeAllowAll, ModelSettingsPath: filepath.Join(dir, "models.json"),
	}, func(line string) { t.Log(line) })
	var err error
	if rt.snapshots, err = snapshot.Open(filepath.Join(dir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	if rt.devices, err = trust.OpenStore(dir); err != nil {
		t.Fatal(err)
	}
	if rt.key, err = trust.OpenKey(dir); err != nil {
		t.Fatal(err)
	}
	if err := rt.openRecord(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rt.closeRecord)
	if err := rt.openJobs(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rt.background.StopAll)
	if rt.sessions, err = agent.OpenSessionStore(filepath.Join(dir, "sessions"), rt.snapshots); err != nil {
		t.Fatal(err)
	}
	rt.models = openModels(t, dir, &model.Settings{
		Providers: map[string]model.ProviderCredential{"openai-compatible": {APIKey: "sk-test", BaseURL: modelURL + "/v1"}},
		ManualModels: []model.ManualModel{{
			Backend: model.BackendDirect, Provider: model.ProviderOpenAICompatible, Model: "gpt-test", Name: "GPT Test",
			Capabilities: model.Capabilities{Tools: true, Thinking: true, ContextWindow: 128000},
		}},
	})
	rt.toolbox = tools.NewRegistry()
	rt.projects = project.NewResolver(projectDirectory{rt}, filepath.Join(dir, "projects.json"))
	rt.nodeCfg = nodeSettings{ThinkingLevel: "medium", DefaultModel: testModel}
	return rt
}

// answerText streams one short answer.
func answerText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	said, _ := json.Marshal(text)
	for _, chunk := range []string{
		`"choices":[{"index":0,"delta":{"role":"assistant","content":` + string(said) + `},"finish_reason":null}]`,
		`"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]`,
		`"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}`,
	} {
		_, _ = fmt.Fprintf(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"gpt-test",%s}`+"\n\n", chunk)
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}

// served is a node that GUIs connect to. Each model call waits in asked until
// the test lets it end.
type served struct {
	*testing.T
	rt       *Runtime
	url      string
	keys     map[string]*trust.Key
	registry *trust.Registry
	asked    chan chan struct{}
	session  string
}

func serveNode(t *testing.T) *served {
	t.Helper()
	s := &served{T: t, keys: map[string]*trust.Key{}, asked: make(chan chan struct{}, 4)}
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		end := make(chan struct{})
		s.asked <- end
		select {
		case <-end:
		case <-r.Context().Done():
		}
		answerText(w, "done")
	}))
	t.Cleanup(modelServer.Close)
	s.rt = newNode(t, modelServer.URL)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var err error
	s.keys["node-1"] = s.rt.key
	for _, name := range []string{"hub", "ui", "node-2", "stranger"} {
		s.keys[name], err = trust.NewKey()
		must(err)
	}
	_, codes, err := trust.NewCodes(s.keys["hub"].ID(), s.keys["ui"].ID())
	must(err)
	entry, err := trust.Found(s.keys["ui"], "ui", s.keys["hub"].ID(), codes)
	must(err)
	s.registry, err = trust.ReadLog([]trust.Signed{entry})
	must(err)
	for _, name := range []string{"node-1", "node-2"} {
		entry, err := s.registry.SignAdd(s.keys["ui"], trust.Device{Key: s.keys[name].ID(), Role: trust.RoleNode, Name: name, SealKey: s.keys[name].SealID()})
		must(err)
		s.registry, err = s.registry.Append(entry)
		must(err)
	}
	must(s.rt.devices.Pin("", s.registry))
	s.rt.inbox = trust.NewInbox(s.rt.key)
	server := httptest.NewUnstartedServer(s.rt.guiHandler())
	server.TLS, err = s.rt.key.ServerTLS()
	must(err)
	server.StartTLS()
	t.Cleanup(server.Close)
	s.url = server.URL
	created, err := s.rt.handleRequest(context.Background(), "sessions.create", json.RawMessage(`{}`))
	must(err)
	s.session = created.(map[string]any)["session_id"].(string)
	return s
}

type screen struct {
	*served
	ws   *websocket.Conn
	id   int
	seen []map[string]any
}

func (s *served) connect() *screen {
	s.Helper()
	client, err := conn.Dial(s.keys["ui"], s.url, s.keys["node-1"].ID())
	if err != nil {
		s.Fatal(err)
	}
	ws, err := client.WebSocket(context.Background())
	if err != nil {
		s.Fatal(err)
	}
	s.Cleanup(func() { _ = ws.Close() })
	return &screen{served: s, ws: ws}
}

func (c *screen) next(match func(map[string]any) bool) map[string]any {
	c.Helper()
	for index, message := range c.seen {
		if match(message) {
			c.seen = append(c.seen[:index:index], c.seen[index+1:]...)
			return message
		}
	}
	for {
		_ = c.ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		var message map[string]any
		if err := c.ws.ReadJSON(&message); err != nil {
			c.Fatalf("no matching message: %v (seen %v)", err, c.seen)
		}
		if match(message) {
			return message
		}
		c.seen = append(c.seen, message)
	}
}

func (c *screen) start(method string, params any) int {
	c.Helper()
	c.id++
	if err := c.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params}); err != nil {
		c.Fatal(err)
	}
	return c.id
}

func (c *screen) answer(id int) map[string]any {
	c.Helper()
	return c.next(func(message map[string]any) bool { return message["method"] == nil && message["id"] == float64(id) })
}

func (c *screen) call(method string, params any) map[string]any {
	c.Helper()
	answer := c.answer(c.start(method, params))
	if answer["error"] != nil {
		c.Fatalf("%s: %v", method, answer["error"])
	}
	return answer["result"].(map[string]any)
}

// instruct begins an instruction; result reads what the node signed.
func (c *screen) instruct(method string, params any) (result func() (map[string]any, error)) {
	c.Helper()
	node, _ := c.registry.Node("node-1")
	raw, _ := json.Marshal(params)
	signed, err := c.keys["ui"].SignInstruction(c.registry, node, c.rt.inbox.Run(), method, raw, false)
	if err != nil {
		c.Fatal(err)
	}
	id := c.start("nodes.instruct", map[string]any{"instruction": signed})
	return func() (map[string]any, error) {
		c.Helper()
		raw, _ := json.Marshal(c.answer(id)["result"])
		var answer trust.Signed
		if err := json.Unmarshal(raw, &answer); err != nil {
			c.Fatal(err)
		}
		data, err := trust.OpenAnswer(node, signed, answer)
		if err != nil {
			return nil, err
		}
		var body map[string]any
		return body, json.Unmarshal(data, &body)
	}
}

func (c *screen) prompt() func() (map[string]any, error) {
	c.Helper()
	return c.instruct("sessions.prompt", map[string]any{"session_id": c.session, "blocks": []any{map[string]any{"type": "text", "text": "go"}}})
}

func (c *screen) listed() map[string]any {
	c.Helper()
	return c.call("sessions.list", map[string]any{})["sessions"].([]any)[0].(map[string]any)
}

func TestOnlyAGUIReachesANode(t *testing.T) {
	s := serveNode(t)
	for _, test := range []struct {
		name, method, path string
		want               int
	}{
		{"ui", "GET", "/api/projects", 200},
		{"stranger", "GET", "/api/projects", 401},
		{"stranger", "GET", "/ws", 401},
		{"node-2", "GET", "/api/projects", 403},
		{"node-2", "GET", "/ws", 403},
		{"hub", "GET", "/api/projects", 401},
		{"ui", "POST", "/api/projects", 405},
		{"ui", "GET", "/api/devices", 404},
	} {
		tls, err := s.keys[test.name].ClientTLS(s.keys["node-1"].ID())
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: tls}}
		request, _ := http.NewRequest(test.method, s.url+test.path, bytes.NewReader(nil))
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		client.CloseIdleConnections()
		if response.StatusCode != test.want {
			t.Errorf("%s %s as %s = %d %s, want %d", test.method, test.path, test.name, response.StatusCode, body, test.want)
		}
	}
}

func TestASessionHasOneTurnAtATime(t *testing.T) {
	s := serveNode(t)
	first, second := s.connect(), s.connect()
	running := first.prompt()
	end := <-s.asked
	if _, err := second.prompt()(); err == nil {
		t.Fatal("a second turn began")
	}
	if status := second.listed()["status"]; status != domain.SessionActive {
		t.Fatalf("status = %v", status)
	}
	// The turn goes on when the GUI that asked is gone.
	_ = first.ws.Close()
	close(end)
	for deadline := time.Now().Add(5 * time.Second); second.listed()["status"] != domain.SessionIdle; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the ended turn still holds the session")
		}
	}
	_ = running
	again := second.prompt()
	close(<-s.asked)
	if result, err := again(); err != nil || result["stop_reason"] != "end_turn" {
		t.Fatalf("result = %v, %v", result, err)
	}
}

func TestTheContextUsageCanBeReadDuringATurn(t *testing.T) {
	s := serveNode(t)
	ui := s.connect()
	usage := func() map[string]any {
		t.Helper()
		result, err := ui.instruct("sessions.context_usage", map[string]any{"session_id": s.session})()
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	said := func(usage map[string]any) any { return usage["groups"].([]any)[3].(map[string]any)["tokens"] }
	fresh := usage()
	if fresh["window"] != 128000.0 || said(fresh) != 0.0 || fresh["tokens"] == 0.0 {
		t.Fatalf("a new session: %v", fresh)
	}
	running := ui.prompt()
	end := <-s.asked
	if during := usage(); said(during) == 0.0 {
		t.Fatalf("during the turn: %v", during)
	}
	close(end)
	if _, err := running(); err != nil {
		t.Fatal(err)
	}
	// The model server says that its call took 6 tokens.
	if after := usage(); after["tokens"] != 6.0 {
		t.Fatalf("after the turn: %v", after)
	}
}

func TestOnlyATurnNobodyAskedForTellsItsEnd(t *testing.T) {
	s := serveNode(t)
	ui := s.connect()
	ui.call("sessions.subscribe", map[string]any{"session_id": s.session})
	running := ui.prompt()
	close(<-s.asked)
	if _, err := running(); err != nil {
		t.Fatal(err)
	}
	live, err := s.rt.liveSession(s.session)
	if err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	_, ok := s.rt.begin(live)
	live.mu.Unlock()
	if !ok {
		t.Fatal("the prompt still holds the session")
	}
	s.rt.end(live, false, "", errors.New("no credit"))
	settled := ui.next(func(message map[string]any) bool { return message["method"] == "session.turn_settled" })
	if settled["params"].(map[string]any)["error"] != "no credit" {
		t.Fatalf("the end of the prompt was told: %v", settled)
	}
}

func TestAnArchivedSessionComesBackWhenContinued(t *testing.T) {
	s := serveNode(t)
	ui := s.connect()
	set := func() { ui.call("sessions.set_archived", map[string]any{"session_id": s.session, "archived": true}) }
	set()
	running := ui.prompt()
	end := <-s.asked
	if ui.listed()["archived"] != false {
		t.Fatal("the continued session is still archived")
	}
	set()
	close(end)
	if _, err := running(); err != nil {
		t.Fatal(err)
	}
	if ui.listed()["archived"] != true {
		t.Fatal("a session archived during its turn came back when the turn ended")
	}
}

func TestOnlyWorkWithALimitIsGivenUp(t *testing.T) {
	slow := func() (any, error) { time.Sleep(50 * time.Millisecond); return "done", nil }
	if _, err := within(time.Millisecond, slow); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if result, err := within(-1, slow); err != nil || result != "done" {
		t.Fatalf("result = %v, %v", result, err)
	}
}

func TestAGUIThatComesLaterSeesTheOutputSoFar(t *testing.T) {
	s := serveNode(t)
	path := filepath.Join(t.TempDir(), "output")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	piece := func(ui *screen) map[string]any {
		t.Helper()
		message := ui.next(func(message map[string]any) bool { return message["method"] == "session.stream" })
		return message["params"].(map[string]any)
	}
	first := s.connect()
	first.call("sessions.subscribe", map[string]any{"session_id": s.session})
	write("one\n")
	stop := s.rt.output.Watch(s.session, "call-1", path)
	if got := piece(first); got["kind"] != "tool_output" || got["tool_call_id"] != "call-1" || got["text"] != "one\n" || got["reset"] != true {
		t.Fatalf("got %v", got)
	}
	second := s.connect()
	second.call("sessions.subscribe", map[string]any{"session_id": s.session})
	if got := piece(second); got["text"] != "one\n" || got["reset"] != true || got["seq"] != float64(1) {
		t.Fatalf("got %v", got)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString("two\n"); err != nil {
		t.Fatal(err)
	}
	for _, ui := range []*screen{first, second} {
		if got := piece(ui); got["text"] != "two\n" || got["reset"] != nil || got["seq"] != float64(2) {
			t.Fatalf("got %v", got)
		}
	}
	stop()
	if got := piece(second); got["ended"] != true {
		t.Fatalf("got %v", got)
	}
}
