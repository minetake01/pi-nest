package guilink_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// answering is a model that repeats the last thing it was told.
func answering(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content any }
		}
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		said, _ := json.Marshal("re: " + fmt.Sprint(body.Messages[len(body.Messages)-1].Content))
		rw.Header().Set("Content-Type", "text/event-stream")
		chunk := `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}` + "\n\n"
		fmt.Fprintf(rw, chunk, `{"role":"assistant","content":`+string(said)+`}`, "null")
		fmt.Fprintf(rw, chunk, "{}", `"stop"`)
		fmt.Fprint(rw, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1"
}

func (g *gui) useModel(url string) {
	g.Helper()
	g.rpcOK("nodes.set_provider", map[string]any{"node_id": "PC-1", "provider": "openai-compatible", "base_url": url})
	g.rpcOK("nodes.set_manual_model", map[string]any{"node_id": "PC-1", "provider": "openai-compatible", "model": "m", "capabilities": map[string]any{"tools": true}})
	g.rpcOK("nodes.set_defaults", map[string]any{"node_id": "PC-1", "model": "direct:openai-compatible/m"})
}

func (g *gui) session(params map[string]any) (id string, project *string) {
	g.Helper()
	params["node_id"] = "PC-1"
	var created struct {
		SessionID string  `json:"session_id"`
		ProjectID *string `json:"project_id"`
	}
	if err := g.rpc("sessions.create", params, &created); err != nil {
		g.Fatal(err)
	}
	return created.SessionID, created.ProjectID
}

func (g *gui) sayOK(session, text string) {
	g.Helper()
	if err := g.say(session, text); err != nil {
		g.Fatal(err)
	}
}

type listed struct {
	SessionID string  `json:"session_id"`
	ProjectID *string `json:"project_id"`
	Title     string
	Status    string
	Archived  bool
	NoMemory  bool `json:"no_memory"`
}

func (g *gui) find(session string) (found listed) {
	g.Helper()
	var list struct{ Sessions []listed }
	if err := g.rpc("sessions.list", map[string]any{"limit": 1000}, &list); err != nil {
		return found
	}
	for _, item := range list.Sessions {
		if item.SessionID == session {
			return item
		}
	}
	return found
}

func (g *gui) waiting() int {
	g.Helper()
	var state struct {
		Waiting int
		Refused string
	}
	if err := g.rpc("node_record.sync", map[string]any{}, &state); err != nil {
		return -1
	}
	if state.Refused != "" {
		g.Fatalf("the Hub refused: %s", state.Refused)
	}
	return state.Waiting
}

// second is a GUI on a PC without a node, which sees only what the Hub has.
func (w *world) second(code string) *gui {
	w.Helper()
	other := w.gui("PC-2")
	other.do("recover", map[string]any{"url": w.url, "code": code}, nil)
	other.connect(w)
	eventually(w.T, "the tunnel", func() bool { return other.way("PC-1") == "tunnel" })
	return other
}

func TestWorkGoesOnWhileTheHubIsAwayAndReachesItLater(t *testing.T) {
	w := newWorld(t)
	g, codes := w.founder()
	g.node()
	g.useModel(answering(t))
	before, _ := g.session(map[string]any{})
	g.sayOK(before, "one")

	w.stop()
	g.sayOK(before, "two")
	folder := t.TempDir()
	during, project := g.session(map[string]any{"local_path": folder, "no_memory": true})
	if project == nil {
		t.Fatal("the folder got no project")
	}
	g.sayOK(during, "three")
	g.rpcOK("sessions.set_title", map[string]any{"session_id": during, "title": "Named offline"})
	g.rpcOK("sessions.set_archived", map[string]any{"session_id": before, "archived": true})
	if said := g.recorded(before, "assistant_message"); len(said) != 2 || said[1] != "re: two" {
		t.Fatalf("answers = %q", said)
	}
	if item := g.find(during); item.Title != "Named offline" || item.Status != "idle" {
		t.Fatalf("session = %+v", item)
	}
	var found struct{ Events []any }
	g.do("http_get", map[string]any{"path": "/api/events/search?q=three&limit=100"}, &found)
	if len(found.Events) != 2 {
		t.Fatalf("found %d events", len(found.Events))
	}
	var context struct {
		Records []struct{ Digest string }
	}
	if err := g.rpc("sessions.context", map[string]any{"session_id": during}, &context); err != nil || len(context.Records) == 0 {
		t.Fatalf("context: %v", err)
	}
	digest := ""
	for _, record := range context.Records {
		if record.Digest != "" {
			digest = record.Digest
		}
	}
	g.do("http_get", map[string]any{"path": "/api/snapshots/" + digest}, nil)
	if err := g.rpc("memory.edit", map[string]any{}, nil); err == nil || !strings.Contains(err.Error(), "Hub") {
		t.Fatalf("memory without the Hub: %v", err)
	}
	if g.waiting() < 5 {
		t.Fatalf("only %d waiting", g.waiting())
	}

	w.start()
	eventually(t, "the delivery", func() bool { return g.waiting() == 0 })
	other := w.second(codes[0])
	if said := other.recorded(before, "user_message"); strings.Join(said, ",") != "one,two" {
		t.Fatalf("the Hub has %q", said)
	}
	if said := other.recorded(during, "assistant_message"); len(said) != 1 || said[0] != "re: three" {
		t.Fatalf("the Hub has %q", said)
	}
	if item := other.find(during); item.Title != "Named offline" || item.ProjectID == nil || *item.ProjectID != *project {
		t.Fatalf("on the Hub: %+v", item)
	}
	if !other.find(during).NoMemory || other.find(before).NoMemory {
		t.Fatal("the Hub does not know which session is kept out of memory")
	}
	if !other.find(before).Archived {
		t.Fatal("the Hub does not know of the archive")
	}
	other.do("http_get", map[string]any{"path": "/api/snapshots/" + digest}, nil)

	// The other way round: what another PC changes gets here.
	other.rpcOK("sessions.set_title", map[string]any{"session_id": before, "title": "Named elsewhere"})
	eventually(t, "the new name", func() bool { return g.find(before).Title == "Named elsewhere" })
	other.sayOK(before, "four")
	if said := g.recorded(before, "assistant_message"); len(said) != 3 || said[2] != "re: four" {
		t.Fatalf("answers = %q", said)
	}
	eventually(t, "the session to come back from the archive", func() bool { return !g.find(before).Archived })
}

func TestAGUIAndItsNodeStartWithoutTheHub(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	node := g.node()
	g.useModel(answering(t))
	session, _ := g.session(map[string]any{})
	g.sayOK(session, "one")
	eventually(t, "the delivery", func() bool { return g.waiting() == 0 })
	node.Stop()
	g.Close()
	w.stop()

	again := g.again()
	var state struct {
		State  string
		Online bool
	}
	if err := again.try("connect", map[string]any{"url": w.url}, nil); err == nil {
		t.Fatal("connected without a Hub and without a node")
	}
	again.do("connect", map[string]any{"url": w.url, "node": true}, &state)
	if state.State != "connected" || state.Online {
		t.Fatalf("state = %+v", state)
	}
	again.node()
	again.sayOK(session, "two")
	if said := again.recorded(session, "assistant_message"); len(said) != 2 {
		t.Fatalf("answers = %q", said)
	}
	w.start()
	eventually(t, "the Hub", func() bool { return again.rpc("tokens.list", map[string]any{}, nil) == nil })
	eventually(t, "the delivery", func() bool { return again.waiting() == 0 })
}

// TestTheRecordOfOlderSessionsComesFromTheHub starts a node that has sessions
// but no record of its own yet.
func TestTheRecordOfOlderSessionsComesFromTheHub(t *testing.T) {
	w := newWorld(t)
	g, _ := w.founder()
	node := g.node()
	g.useModel(answering(t))
	session, _ := g.session(map[string]any{"no_memory": true})
	g.sayOK(session, "one")
	g.rpcOK("sessions.set_title", map[string]any{"session_id": session, "title": "Old"})
	eventually(t, "the delivery", func() bool { return g.waiting() == 0 })
	node.Stop()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(g.nodeDir, "record.sqlite"+suffix))
	}
	g.node()
	eventually(t, "the import", func() bool {
		var list struct{ Records []any }
		return g.find(session).Title == "Old" && g.rpc("sessions.context", map[string]any{"session_id": session}, &list) == nil
	})
	time.Sleep(500 * time.Millisecond)
	w.stop()
	if !g.find(session).NoMemory {
		t.Fatal("the import forgot that the session is kept out of memory")
	}
	if said := g.recorded(session, "user_message"); len(said) != 1 || said[0] != "one" {
		t.Fatalf("imported %q", said)
	}
	g.sayOK(session, "two")
}
