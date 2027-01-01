package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/recorddb"
)

func TestSkillCommandSendsOriginalTextAndBodyInOneRequest(t *testing.T) {
	var mu sync.Mutex
	var requests [][]any
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		requests = append(requests, payload.Messages)
		mu.Unlock()
		answerText(w, "ok")
	}))
	defer modelServer.Close()

	rt := newNode(t, modelServer.URL)
	skillDir := filepath.Join(rt.config.StateDir, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: review\ndescription: Review changes\n---\nInspect the diff and report issues."
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skill), 0o600); err != nil {
		t.Fatal(err)
	}

	created, err := rt.handleRequest(context.Background(), "sessions.create", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("session_create: %v", err)
	}
	sessionID := created.(map[string]any)["session_id"].(string)
	prompt := fmt.Sprintf(`{"session_id":%q,"blocks":[{"type":"text","text":"/review focus on auth"}]}`, sessionID)
	result, err := rt.handleRequest(context.Background(), "sessions.prompt", json.RawMessage(prompt))
	if err != nil {
		t.Fatalf("session_prompt: %v", err)
	}
	if result.(map[string]any)["stop_reason"] != "end_turn" {
		t.Fatalf("result = %+v", result)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("model requests = %d, want 1", len(requests))
	}
	text := fmt.Sprint(requests[0]...)
	command := strings.Index(text, "/review focus on auth")
	body := strings.Index(text, "<skill name=\"review\" path=\""+filepath.Join(skillDir, "SKILL.md")+"\">\nInspect the diff and report issues.\n</skill>")
	if command < 0 || body < command {
		t.Fatalf("the command and then the skill are not in the request: %s", text)
	}
	events, err := rt.recordDB.ReadEvents(context.Background(), recorddb.EventQuery{SessionID: &sessionID, Kinds: []string{"user_message"}})
	if err != nil {
		t.Fatal(err)
	}
	said := []string{}
	for _, event := range events {
		said = append(said, event.Text())
	}
	if len(said) != 1 || said[0] != "/review focus on auth" {
		t.Fatalf("recorded as said by the user: %q", said)
	}
}
