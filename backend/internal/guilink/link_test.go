package guilink_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/definitions"
	"github.com/minetake01/pi-nest/backend/internal/guilink"
	"github.com/minetake01/pi-nest/backend/internal/hub"
	"github.com/minetake01/pi-nest/backend/internal/memory"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
	"github.com/minetake01/pi-nest/backend/internal/runtime"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// world is a real Hub that real GUIs and nodes connect to.
type world struct {
	*testing.T
	dir, code, url string
	blobs          blob.Store
	devices        *trust.Store
	// stop ends the Hub, start brings it back at the same address.
	stop, start func()
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{T: t, dir: t.TempDir(), code: trust.NewCode()}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var err error
	w.blobs, err = blob.NewLocal(filepath.Join(w.dir, "blobs"))
	must(err)
	key, err := trust.OpenKey(w.dir)
	must(err)
	w.devices, err = trust.OpenStore(w.dir)
	must(err)
	address := "127.0.0.1:0"
	w.start = func() {
		t.Helper()
		db, err := recorddb.Open(context.Background(), filepath.Join(w.dir, "hub.sqlite"))
		must(err)
		service, err := hub.New(hub.Options{
			DB: db, Blobs: w.blobs, Memory: memory.NewStore(w.blobs, db), Activity: hub.NewActivity(), Logger: func(string) {},
			Dir: w.dir, Key: key, Devices: w.devices, SetupCode: w.code,
			HeartbeatInterval: time.Second, HeartbeatTimeout: time.Minute,
		})
		must(err)
		server := httptest.NewUnstartedServer(service.Handler())
		server.TLS, err = key.ServerTLS()
		must(err)
		_ = server.Listener.Close()
		server.Listener, err = net.Listen("tcp", address)
		must(err)
		address = server.Listener.Addr().String()
		server.StartTLS()
		w.url = server.URL
		w.stop = sync.OnceFunc(func() { service.Close(); server.CloseClientConnections(); server.Close(); _ = db.Close() })
	}
	w.start()
	t.Cleanup(func() { w.stop() })
	return w
}

type gui struct {
	*testing.T
	*guilink.Link
	dir     string
	nodeDir string
	numbers chan string
}

func (w *world) gui(name string) *gui {
	w.Helper()
	g := &gui{T: w.T, dir: w.TempDir(), nodeDir: w.TempDir(), numbers: make(chan string, 1)}
	return g.open(name)
}

// again is the same GUI after a restart.
func (g *gui) again() *gui {
	return (&gui{T: g.T, dir: g.dir, nodeDir: g.nodeDir, numbers: g.numbers}).open("PC-1")
}

func (g *gui) open(name string) *gui {
	g.Helper()
	link, err := guilink.New(guilink.Options{Dir: g.dir, NodeDir: g.nodeDir, Name: name, NodeName: name}, func(event string, payload any) {
		if event == "pairing-number" {
			g.numbers <- payload.(string)
		}
	})
	if err != nil {
		g.Fatal(err)
	}
	g.Link = link
	g.Cleanup(link.Close)
	return g
}

func (g *gui) try(method string, params any, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		g.Fatal(err)
	}
	value, err := g.Handle(context.Background(), method, raw)
	if err != nil {
		return err
	}
	if result != nil {
		data, _ := json.Marshal(value)
		return json.Unmarshal(data, result)
	}
	return nil
}

func (g *gui) do(method string, params any, result any) {
	g.Helper()
	if err := g.try(method, params, result); err != nil {
		g.Fatalf("%s: %v", method, err)
	}
}

func (g *gui) rpc(method string, params any, result any) error {
	return g.try("rpc", map[string]any{"method": method, "params": params}, result)
}

func (w *world) founder() (*gui, []string) {
	w.Helper()
	g := w.gui("PC-1")
	var state struct{ State string }
	g.do("connect", map[string]any{"url": w.url}, &state)
	if state.State != "set_up" {
		w.Fatalf("state = %q", state.State)
	}
	var made struct{ Codes []string }
	g.do("set_up", map[string]any{"url": w.url, "code": w.code}, &made)
	g.connect(w)
	return g, made.Codes
}

func (g *gui) connect(w *world) {
	g.Helper()
	var state struct{ State, Notice string }
	g.do("connect", map[string]any{"url": w.url}, &state)
	if state.State != "connected" {
		g.Fatalf("state = %+v", state)
	}
}

// node starts the node of the GUI's PC the way the desktop shell does.
func (g *gui) node() *runtime.Runtime {
	g.Helper()
	g.do("prepare_node", map[string]any{}, nil)
	catalog := httptest.NewServer(http.NotFoundHandler())
	g.Cleanup(catalog.Close)
	cfg, err := config.LoadFrom(func(name string) string {
		return map[string]string{"PI_NEST_NODE_ID": "ignored", "PI_NEST_NODE_STATE_DIR": g.nodeDir, "PI_NEST_NODE_HOST": "127.0.0.1", "PI_NEST_NODE_PORT": "0", "PI_NEST_MODELS_DEV_URL": catalog.URL}[name]
	})
	if err != nil {
		g.Fatal(err)
	}
	node := runtime.New(cfg, func(line string) { g.Log(line) })
	if err := node.Start(context.Background()); err != nil {
		g.Fatal(err)
	}
	g.Cleanup(node.Stop)
	eventually(g.T, "the direct connection", func() bool { return g.way("PC-1") == "direct" })
	return node
}

// way is how the GUI reaches a node: "direct", "tunnel" or not at all.
func (g *gui) way(name string) string {
	var list struct {
		Nodes []struct {
			NodeID         string `json:"node_id"`
			Online, Direct bool
		}
	}
	_ = g.rpc("nodes.list", map[string]any{}, &list)
	for _, node := range list.Nodes {
		switch {
		case node.NodeID != name || !node.Online:
		case node.Direct:
			return "direct"
		default:
			return "tunnel"
		}
	}
	return ""
}

func (g *gui) rpcOK(method string, params any) {
	g.Helper()
	if err := g.rpc(method, params, nil); err != nil {
		g.Fatalf("%s: %v", method, err)
	}
}

// eventually waits long, because a busy machine can take many times as long.
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

type waiting struct {
	Pairings []struct{ Key, Name, State, Number string }
}

func TestASecondGUIJoinsWhenTheNumbersMatch(t *testing.T) {
	w := newWorld(t)
	first, _ := w.founder()
	if err := w.gui("PC-X").try("set_up", map[string]any{"url": w.url, "code": w.code}, nil); err == nil {
		t.Fatal("the Hub was set up twice")
	}
	second := w.gui("PC-2")
	joined := make(chan error, 1)
	go func() { joined <- second.try("pair", map[string]any{"url": w.url}, nil) }()

	var list waiting
	eventually(t, "the request", func() bool { first.do("pairings", nil, &list); return len(list.Pairings) == 1 })
	key := list.Pairings[0].Key
	if err := first.try("pair_accept", map[string]any{"key": key}, nil); err == nil {
		t.Fatal("accepted without comparing")
	}
	first.do("pair_answer", map[string]any{"key": key}, nil)
	number := <-second.numbers
	eventually(t, "the number", func() bool { first.do("pairings", nil, &list); return list.Pairings[0].Number != "" })
	if list.Pairings[0].Number != number {
		t.Fatalf("numbers differ: %q and %q", list.Pairings[0].Number, number)
	}
	first.do("pair_accept", map[string]any{"key": key}, nil)
	if err := <-joined; err != nil {
		t.Fatal(err)
	}
	second.connect(w)

	// The new GUI can use the node at once, and cannot after it is revoked.
	first.node()
	eventually(t, "the tunnel", func() bool { return second.way("PC-1") == "tunnel" })
	if err := second.rpc("nodes.settings", map[string]any{"node_id": "PC-1"}, nil); err != nil {
		t.Fatal(err)
	}
	first.do("revoke", map[string]any{"keys": []string{key}}, nil)
	eventually(t, "the cut", func() bool { return second.rpc("nodes.list", map[string]any{}, nil) != nil })
	var state struct{ State, Notice string }
	second.do("connect", map[string]any{"url": w.url}, &state)
	if state.State != "join" || state.Notice == "" {
		t.Fatalf("a revoked GUI got %+v", state)
	}
}

func TestABackupCodeReplacesALostGUI(t *testing.T) {
	w := newWorld(t)
	lost, codes := w.founder()
	lost.node()
	lost.do("put_definition", map[string]any{"kind": "skill", "id": "review", "value": map[string]any{"name": "review", "source": "folder"}}, nil)

	fresh := w.gui("PC-1")
	if err := fresh.try("recover", map[string]any{"url": w.url, "code": trust.NewCode()}, nil); err == nil {
		t.Fatal("an invented code worked")
	}
	fresh.do("recover", map[string]any{"url": w.url, "code": codes[0]}, nil)
	fresh.connect(w)
	if err := w.gui("PC-9").try("recover", map[string]any{"url": w.url, "code": codes[0]}, nil); err == nil {
		t.Fatal("a code worked twice")
	}
	var view struct {
		Self      string
		CodesLeft int `json:"codes_left"`
		Devices   []trust.Member
	}
	fresh.do("devices", nil, &view)
	if view.CodesLeft != trust.CodeCount-1 {
		t.Fatalf("codes left = %d", view.CodesLeft)
	}
	for _, device := range view.Devices {
		if device.Role == trust.RoleGUI && device.Key != view.Self {
			fresh.do("revoke", map[string]any{"keys": []string{device.Key}}, &view)
		}
	}
	for _, device := range view.Devices {
		if device.Revoked == (device.Key == view.Self) {
			t.Errorf("after the recovery: %+v", device)
		}
	}
	// The name is free again, and the skill outlives the GUI that signed it.
	fresh.node()
	if _, err := os.Stat(filepath.Join(fresh.nodeDir, "skills", "review")); err != nil {
		t.Fatal(err)
	}
}

func TestARevokedNodeEnds(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	node := g.node()
	var view struct{ Devices []trust.Member }
	g.do("devices", nil, &view)
	for _, device := range view.Devices {
		if device.Role == trust.RoleNode {
			g.do("revoke", map[string]any{"keys": []string{device.Key}}, nil)
		}
	}
	select {
	case <-node.Failed():
	case <-time.After(10 * time.Second):
		t.Fatal("the revoked node goes on")
	}
}

// TestANewPCTakesTheNameOfARevokedOne starts the second node from an empty
// folder, so that it counts its connections from the beginning again.
func TestANewPCTakesTheNameOfARevokedOne(t *testing.T) {
	w := newWorld(t)
	lost, codes := w.founder()
	lost.node().Stop()
	lost.node().Stop()

	fresh := w.gui("PC-1")
	fresh.do("recover", map[string]any{"url": w.url, "code": codes[0]}, nil)
	fresh.connect(w)
	var view struct {
		Self    string
		Devices []trust.Member
	}
	fresh.do("devices", nil, &view)
	for _, device := range view.Devices {
		if device.Role == trust.RoleGUI && device.Key != view.Self {
			fresh.do("revoke", map[string]any{"keys": []string{device.Key}}, nil)
		}
	}
	var list struct{ Nodes []any }
	if err := fresh.rpc("nodes.list", map[string]any{}, &list); err != nil || len(list.Nodes) != 0 {
		t.Fatalf("the revoked PC is still listed: %v %v", list.Nodes, err)
	}
	fresh.node()
}
func TestSecretsPassTheHubUnread(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	g.node()
	secret := "sk-very-secret"
	if err := g.rpc("nodes.set_provider", map[string]any{"node_id": "PC-1", "provider": "openai", "api_key": secret}, nil); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(g.nodeDir, "models.json"))
	if err != nil || !strings.Contains(string(saved), secret) {
		t.Fatalf("the node did not get the key: %v", err)
	}
}

func TestANodeKeepsItsSkillsWhenTheHubForgesOthers(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	put := func(id string) {
		g.do("put_definition", map[string]any{"kind": "skill", "id": id, "value": map[string]any{"name": id, "source": "folder"}}, nil)
	}
	put("one")
	old, err := w.blobs.Get(context.Background(), "definitions/signed.json")
	if err != nil {
		t.Fatal(err)
	}
	put("two")
	node := g.node()
	node.Stop()
	has := func(id string) bool {
		_, err := os.Stat(filepath.Join(g.nodeDir, "skills", id))
		return err == nil
	}
	if !has("one") || !has("two") {
		t.Fatal("the signed skills are missing")
	}
	hubKey, _ := trust.OpenKey(w.dir)
	forged, _ := hubKey.Sign("definitions", map[string]any{"version": 9, "items": []any{}})
	fake, _ := json.Marshal(map[string]any{"manifest": forged, "items": map[string]string{}})
	for name, data := range map[string][]byte{"older": old.Data, "forged": fake, "empty": []byte(`{"manifest":null,"items":{}}`)} {
		if _, err := w.blobs.Put(context.Background(), "definitions/signed.json", data, "application/json"); err != nil {
			t.Fatal(err)
		}
		again := g.node()
		again.Stop()
		if !has("one") || !has("two") {
			t.Fatalf("the node followed %s definitions", name)
		}
	}
}

func TestAFolderSkillTravelsAsAnArchive(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: Reviewer\ndescription: Looks at a change\n---\nfolder body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "scripts", "run.sh"), []byte("echo hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var inspected struct {
		Name  string
		Files []struct{ Path string }
	}
	g.do("inspect_folder", map[string]any{"path": folder}, &inspected)
	if inspected.Name != filepath.Base(folder) || len(inspected.Files) != 2 {
		t.Fatalf("inspected = %+v", inspected)
	}
	g.do("put_definition", map[string]any{"kind": "skill", "id": "reviewer", "value": map[string]any{
		"source": "folder", "install_command": nil, "folder_path": folder,
	}}, nil)
	var listed struct {
		Skills []struct {
			Name, Description, Archive string
			Files                      []map[string]any
		}
	}
	g.do("definitions", nil, &listed)
	if len(listed.Skills) != 1 || listed.Skills[0].Name != "Reviewer" || listed.Skills[0].Description != "Looks at a change" ||
		listed.Skills[0].Archive == "" || len(listed.Skills[0].Files) != 2 {
		t.Fatalf("listed = %+v", listed)
	}
	for _, file := range listed.Skills[0].Files {
		if _, ok := file["content_base64"]; ok {
			t.Fatalf("the listing carries file contents: %v", file)
		}
	}
	stored, err := w.blobs.Get(context.Background(), "definitions/signed.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored.Data), "folder body") || strings.Contains(string(stored.Data), "content_base64") {
		t.Fatal("the signed definitions still carry file contents")
	}
	g.node()
	eventually(t, "the installed skill", func() bool {
		_, err := os.Stat(filepath.Join(g.nodeDir, "skills", "reviewer", "scripts", "run.sh"))
		return err == nil
	})
	if err := g.try("put_definition", map[string]any{"kind": "skill", "id": "broken", "value": map[string]any{
		"name": "broken", "source": "folder",
		"archive": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"files":   []any{},
	}}, nil); err == nil || !strings.Contains(err.Error(), "定義のファイルが Hub にありません") {
		t.Fatalf("a definition without its archive was accepted: %v", err)
	}
}

func TestLegacyDefinitionsMoveIntoArchivesWhenLoaded(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	key, err := trust.OpenKey(g.dir)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("legacy body"))
	legacy, err := json.Marshal(map[string]any{
		"id": "legacy", "name": "Legacy", "source": "folder",
		"files": []map[string]any{{"path": "SKILL.md", "content_base64": encoded}},
	})
	if err != nil {
		t.Fatal(err)
	}
	placed, err := definitions.Bundle{}.Put(key, definitions.Manifest{}, definitions.KindSkill, "legacy", legacy)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(placed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.blobs.Put(context.Background(), "definitions/signed.json", data, "application/json"); err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Skills []struct {
			Archive string
			Files   []map[string]any
		}
	}
	g.do("definitions", nil, &listed)
	if len(listed.Skills) != 1 || listed.Skills[0].Archive == "" || len(listed.Skills[0].Files) != 1 {
		t.Fatalf("listed = %+v", listed)
	}
	if _, ok := listed.Skills[0].Files[0]["content_base64"]; ok {
		t.Fatalf("the legacy file stayed inline: %v", listed.Skills[0].Files[0])
	}
	stored, err := w.blobs.Get(context.Background(), "definitions/signed.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored.Data), "content_base64") {
		t.Fatal("the signed definitions still carry file contents")
	}
	if _, err := w.blobs.Head(context.Background(), "definitions/archives/"+listed.Skills[0].Archive); err != nil {
		t.Fatal(err)
	}
	g.node()
	eventually(t, "the migrated skill", func() bool {
		raw, err := os.ReadFile(filepath.Join(g.nodeDir, "skills", "legacy", "SKILL.md"))
		return err == nil && string(raw) == "legacy body"
	})
}

// TestAPersonApprovesWhatTheNodeAsked runs a whole turn through a model that
// wants to run a command.
func TestAPersonApprovesWhatTheNodeAsked(t *testing.T) {
	approveInATurn(t, 1, func(g *gui, session string, request any) {
		g.rpcOK("permissions.respond", map[string]any{"session_id": session, "request_id": request, "decision": "allow_once"})
	})
}

// TestAllowingAllAppliesToTheRunningTurn covers the command that waits and the
// one that follows.
func TestAllowingAllAppliesToTheRunningTurn(t *testing.T) {
	approveInATurn(t, 2, func(g *gui, _ string, _ any) {
		g.rpcOK("nodes.update_settings", map[string]any{"node_id": "PC-1", "approval_mode": "allow_all"})
	})
}

// approveInATurn has the model run commands one after another, and approves once.
func approveInATurn(t *testing.T, commands int, approve func(g *gui, session string, request any)) {
	t.Helper()
	answered := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	model := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call > 1 {
			<-answered
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		delta, finish := `{"role":"assistant","content":"done"}`, "stop"
		if call <= commands {
			name := "bash"
			if os.PathSeparator == '\\' {
				name = "pwsh"
			}
			delta = fmt.Sprintf(`{"role":"assistant","tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":%q,"arguments":"{\"command\":\"echo approved-output\"}"}}]}`, call, name)
			finish = "tool_calls"
		}
		chunk := `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}` + "\n\n"
		fmt.Fprintf(rw, chunk, delta, "null")
		fmt.Fprintf(rw, chunk, "{}", `"`+finish+`"`)
		fmt.Fprint(rw, "data: [DONE]\n\n")
	}))
	defer model.Close()

	w := newWorld(t)
	g, _ := w.founder()
	g.node()
	node := map[string]any{"node_id": "PC-1"}
	with := func(more map[string]any) map[string]any {
		for key, value := range node {
			more[key] = value
		}
		return more
	}
	g.rpcOK("nodes.set_provider", with(map[string]any{"provider": "openai-compatible", "base_url": model.URL + "/v1"}))
	g.rpcOK("nodes.set_manual_model", with(map[string]any{"provider": "openai-compatible", "model": "m", "capabilities": map[string]any{"tools": true}}))
	g.rpcOK("nodes.set_defaults", with(map[string]any{"model": "direct:openai-compatible/m"}))
	g.rpcOK("nodes.update_settings", with(map[string]any{"approval_mode": "supervised"}))
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := g.rpc("sessions.create", with(map[string]any{}), &created); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		ended <- g.rpc("sessions.prompt", map[string]any{"session_id": created.SessionID, "blocks": []any{map[string]any{"type": "text", "text": "go"}}}, nil)
	}()
	var asked struct {
		Permissions []map[string]any
	}
	eventually(t, "the question", func() bool {
		return g.rpc("permissions.list", map[string]any{}, &asked) == nil && len(asked.Permissions) == 1
	})
	request := asked.Permissions[0]
	if request["command"] != "echo approved-output" {
		t.Fatalf("request = %v", request)
	}
	approve(g, created.SessionID, request["request_id"])
	eventually(t, "the end of the question", func() bool {
		return g.rpc("permissions.list", map[string]any{}, &asked) == nil && len(asked.Permissions) == 0
	})
	close(answered)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	var events struct {
		Events []struct {
			Kind    string
			Payload map[string]any
		}
	}
	g.do("http_get", map[string]any{"path": "/api/events?session_id=" + created.SessionID}, &events)
	ran := 0
	for _, event := range events.Events {
		if event.Kind == "tool_result" && strings.Contains(fmt.Sprint(event.Payload["text"]), "approved-output") {
			ran++
		}
	}
	if ran != commands {
		t.Fatalf("%d of %d commands ran: %+v", ran, commands, events.Events)
	}
}

// TestAnotherPCSeesTheImagesOfASession lets the agent read an image and show it,
// and removes the file before the other GUI looks.
func TestAnotherPCSeesTheImagesOfASession(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "chart.png")
	if err := os.WriteFile(file, picture.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	address := filepath.ToSlash(file)

	var mu sync.Mutex
	var requests []string
	model := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(body))
		first := len(requests) == 1
		mu.Unlock()
		answer, _ := json.Marshal(map[string]any{"role": "assistant", "content": "![chart](<" + address + ">)"})
		delta, finish := string(answer), "stop"
		if first {
			args, _ := json.Marshal(map[string]any{"path": address})
			delta = fmt.Sprintf(`{"role":"assistant","tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"read","arguments":%q}}]}`, args)
			finish = "tool_calls"
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		chunk := `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}` + "\n\n"
		fmt.Fprintf(rw, chunk, delta, "null")
		fmt.Fprintf(rw, chunk, "{}", `"`+finish+`"`)
		fmt.Fprint(rw, "data: [DONE]\n\n")
	}))
	defer model.Close()

	w := newWorld(t)
	g, codes := w.founder()
	g.node()
	g.rpcOK("nodes.set_provider", map[string]any{"node_id": "PC-1", "provider": "openai-compatible", "base_url": model.URL + "/v1"})
	g.rpcOK("nodes.set_manual_model", map[string]any{"node_id": "PC-1", "provider": "openai-compatible", "model": "m", "capabilities": map[string]any{"tools": true, "images": true}})
	g.rpcOK("nodes.set_defaults", map[string]any{"node_id": "PC-1", "model": "direct:openai-compatible/m"})
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := g.rpc("sessions.create", map[string]any{"node_id": "PC-1"}, &created); err != nil {
		t.Fatal(err)
	}
	g.rpcOK("sessions.prompt", map[string]any{"session_id": created.SessionID, "blocks": []any{map[string]any{"type": "text", "text": "go"}}})
	if len(requests) != 2 || !strings.Contains(requests[1], "data:image/png;base64,") {
		t.Fatalf("the model did not see the image: %d requests", len(requests))
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	// The other GUI sees what the Hub has, which gets the record after the turn.
	eventually(t, "the delivery", func() bool { return g.waiting() == 0 })

	other := w.gui("PC-2")
	other.do("recover", map[string]any{"url": w.url, "code": codes[0]}, nil)
	other.connect(w)
	var events struct {
		Events []struct {
			Kind    string
			Payload struct {
				Images []struct{ Name, SHA256 string }
			}
		}
	}
	other.do("http_get", map[string]any{"path": "/api/events?session_id=" + created.SessionID}, &events)
	shown := map[string]string{}
	for _, event := range events.Events {
		for _, image := range event.Payload.Images {
			var data []byte
			other.do("image", map[string]any{"sha256": image.SHA256}, &data)
			if !bytes.Equal(data, picture.Bytes()) {
				t.Errorf("%s has other bytes", event.Kind)
			}
			shown[event.Kind] = image.Name
		}
	}
	if len(shown) != 2 || shown["tool_result"] != address || shown["assistant_message"] != address {
		t.Fatalf("images = %v", shown)
	}
}
