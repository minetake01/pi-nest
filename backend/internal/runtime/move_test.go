package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/recorddb"
)

func TestAMovedSessionGoesOnInTheOtherProjectWithTheSamePrefix(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		answerText(w, "hello")
	}))
	defer server.Close()
	rt := newNode(t, server.URL)
	ctx := context.Background()
	call := func(method string, params map[string]any) map[string]any {
		t.Helper()
		result, err := rt.handleRequest(ctx, method, json.RawMessage(mustJSON(t, params)))
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return result.(map[string]any)
	}
	wrong, right := t.TempDir(), t.TempDir()
	for folder, rule := range map[string]string{wrong: "the wrong rule", right: "the right rule"} {
		if err := os.WriteFile(filepath.Join(folder, "AGENTS.md"), []byte(rule), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	created := call("sessions.create", map[string]any{"local_path": wrong})
	id := created["session_id"].(string)
	say := func() {
		t.Helper()
		call("sessions.prompt", map[string]any{"session_id": id, "blocks": []map[string]string{{"type": "text", "text": "go"}}})
	}
	say()
	moved := call("sessions.move", map[string]any{"session_id": id, "local_path": right})
	project := *moved["project_id"].(*string)
	if project == *created["project_id"].(*string) || moved["cwd"] != right {
		t.Fatalf("moved = %+v", moved)
	}
	say()

	before, after := bodies[0]["messages"].([]any), bodies[len(bodies)-1]["messages"].([]any)
	if mustJSON(t, before) != mustJSON(t, after[:len(before)]) || mustJSON(t, bodies[0]["tools"]) != mustJSON(t, bodies[len(bodies)-1]["tools"]) {
		t.Errorf("the prefix changed\nfrom %s\n  to %s", mustJSON(t, before), mustJSON(t, after))
	}
	if told := mustJSON(t, after[len(before):]); !strings.Contains(told, "the right rule") || !strings.Contains(told, "moved this conversation") {
		t.Errorf("the model was told %s", told)
	}
	session, err := rt.recordDB.Session(ctx, id)
	if err != nil || *session.ProjectID != project || *session.Cwd != right {
		t.Errorf("record = %+v, %v", session, err)
	}
	events, err := rt.recordDB.ReadEvents(ctx, recorddb.EventQuery{ProjectID: &project})
	if err != nil || len(events) < 4 || *events[0].Meta.ProjectID == project || *events[len(events)-1].Meta.ProjectID != project {
		t.Errorf("events = %+v, %v", events, err)
	}
	for _, bad := range []map[string]any{{}, {"local_path": filepath.Join(right, "none")}, {"project_id": project, "local_path": right}} {
		bad["session_id"] = id
		if _, err := rt.handleRequest(ctx, "sessions.move", json.RawMessage(mustJSON(t, bad))); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}
