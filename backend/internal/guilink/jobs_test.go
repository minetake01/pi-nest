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
	"sync"
	"testing"
	"time"
)

// jobTurn runs a turn whose command moves to the background and goes on until
// finish is called. The model's second answer is an error when failing is set.
func jobTurn(t *testing.T, failing bool) (g *gui, session string, requests func() []string, finish func()) {
	t.Helper()
	done := filepath.Join(t.TempDir(), "done")
	var mu sync.Mutex
	var bodies []string
	model := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		call := len(bodies)
		mu.Unlock()
		if call == 2 && failing {
			http.Error(rw, `{"error":{"message":"no credit"}}`, http.StatusBadRequest)
			return
		}
		delta, reason := fmt.Sprintf(`{"role":"assistant","content":"answer %d"}`, call), "stop"
		if call == 1 {
			name, command := "bash", "until [ -e '"+done+"' ]; do sleep 0.05; done; echo build-finished"
			if os.PathSeparator == '\\' {
				name, command = "pwsh", "while (!(Test-Path -LiteralPath '"+done+"')) { Start-Sleep -Milliseconds 50 }; 'build-finished'"
			}
			args, _ := json.Marshal(map[string]any{"command": command, "timeout": 0.2})
			delta = fmt.Sprintf(`{"role":"assistant","tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":%q,"arguments":%q}}]}`, name, args)
			reason = "tool_calls"
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		chunk := `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}` + "\n\n"
		fmt.Fprintf(rw, chunk, delta, "null")
		fmt.Fprintf(rw, chunk, "{}", `"`+reason+`"`)
		fmt.Fprint(rw, "data: [DONE]\n\n")
	}))
	t.Cleanup(model.Close)

	w := newWorld(t)
	g, _ = w.founder()
	g.node()
	g.rpcOK("nodes.set_provider", map[string]any{"node_id": "PC-1", "provider": "openai-compatible", "base_url": model.URL + "/v1"})
	g.rpcOK("nodes.set_manual_model", map[string]any{"node_id": "PC-1", "provider": "openai-compatible", "model": "m", "capabilities": map[string]any{"tools": true}})
	g.rpcOK("nodes.set_defaults", map[string]any{"node_id": "PC-1", "model": "direct:openai-compatible/m"})
	g.rpcOK("nodes.update_settings", map[string]any{"node_id": "PC-1", "approval_mode": "allow_all"})
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := g.rpc("sessions.create", map[string]any{"node_id": "PC-1"}, &created); err != nil {
		t.Fatal(err)
	}
	if err := g.say(created.SessionID, "build it"); (err != nil) != failing {
		t.Fatalf("the first turn: %v", err)
	}
	requests = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
	finish = func() {
		t.Helper()
		if err := os.WriteFile(done, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return g, created.SessionID, requests, finish
}

func (g *gui) say(session, text string) error {
	return g.rpc("sessions.prompt", map[string]any{"session_id": session, "blocks": []any{map[string]any{"type": "text", "text": text}}}, nil)
}

func (g *gui) recorded(session, kind string) []string {
	g.Helper()
	var events struct {
		Events []struct {
			Kind    string
			Payload struct{ Text string }
		}
	}
	g.do("http_get", map[string]any{"path": "/api/events?session_id=" + session}, &events)
	texts := []string{}
	for _, event := range events.Events {
		if event.Kind == kind {
			texts = append(texts, event.Payload.Text)
		}
	}
	return texts
}

func (g *gui) idle(session string) bool {
	var list struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			Status    string
		}
	}
	if g.rpc("sessions.list", map[string]any{}, &list) != nil {
		return false
	}
	for _, item := range list.Sessions {
		if item.SessionID == session {
			return item.Status == "idle"
		}
	}
	return false
}

const (
	news    = `Output:\nbuild-finished`
	nobody  = "The user has not sent a new message."
	oneCall = "answer 3"
)

func TestAFinishedJobContinuesItsSession(t *testing.T) {
	g, session, requests, finish := jobTurn(t, false)
	if got := len(requests()); got != 2 {
		t.Fatalf("%d model calls before the job ended, want 2", got)
	}
	finish()
	eventually(t, "the answer to the end of the job", func() bool {
		said := g.recorded(session, "assistant_message")
		return len(said) == 2 && said[1] == oneCall
	})
	eventually(t, "the end of the turn", func() bool { return g.idle(session) })
	last := requests()[2]
	if !strings.Contains(last, news) || !strings.Contains(last, nobody) {
		t.Fatalf("the model was not told: %s", last)
	}
	if ends := g.recorded(session, "job_ended"); len(ends) != 1 || !strings.Contains(ends[0], "build-finished") {
		t.Fatalf("recorded ends = %q", ends)
	}
	if said := g.recorded(session, "user_message"); len(said) != 1 {
		t.Fatalf("recorded as said by the user: %q", said)
	}
	if err := g.say(session, "thanks"); err != nil {
		t.Fatal(err)
	}
}

func TestAJobTheUserStoppedDoesNotContinueItsSession(t *testing.T) {
	g, session, requests, _ := jobTurn(t, false)
	var answer struct{ Stopped bool }
	if err := g.rpc("jobs.stop", map[string]any{"session_id": session, "job_id": "job-1"}, &answer); err != nil || !answer.Stopped {
		t.Fatalf("answer = %+v, %v", answer, err)
	}
	eventually(t, "the record of the end", func() bool { return len(g.recorded(session, "job_ended")) == 1 })
	time.Sleep(500 * time.Millisecond)
	if got := len(requests()); got != 2 || !g.idle(session) {
		t.Fatalf("%d model calls, want 2: the session went on by itself", got)
	}
	if err := g.say(session, "go on"); err != nil {
		t.Fatal(err)
	}
	if last := requests()[2]; !strings.Contains(last, "job-1 ended: stopped by the user") || strings.Contains(last, nobody) {
		t.Fatalf("the model was told the wrong thing: %s", last)
	}
}

func TestAfterAFailedTurnTheEndOfAJobWaitsForTheUser(t *testing.T) {
	g, session, requests, finish := jobTurn(t, true)
	finish()
	eventually(t, "the record of the end", func() bool { return len(g.recorded(session, "job_ended")) == 1 })
	time.Sleep(500 * time.Millisecond)
	if got := len(requests()); got != 2 || !g.idle(session) {
		t.Fatalf("%d model calls, want 2: the session went on by itself", got)
	}
	if err := g.say(session, "go on"); err != nil {
		t.Fatal(err)
	}
	last := requests()[2]
	if !strings.Contains(last, news) || strings.Contains(last, nobody) {
		t.Fatalf("the model was told the wrong thing: %s", last)
	}
}
