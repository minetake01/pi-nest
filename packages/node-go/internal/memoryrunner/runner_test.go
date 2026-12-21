package memoryrunner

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
	"time"

	"github.com/minetake01/pi-nest/node-go/internal/hub"
)

func TestBuildPromptIncludesOnlyGivenUserMessages(t *testing.T) {
	project := "project-1"
	events := []hub.EventEnvelope{
		{EventID: "e1", SessionID: "s1", Ts: "2026-01-01T00:00:00Z", Seq: 1, Payload: json.RawMessage(`{"text":"Remember the tabs rule"}`), Meta: struct {
			ProjectID *string `json:"project_id"`
		}{ProjectID: &project}},
	}
	prompt := BuildPrompt("memory-1-1", events)
	for _, want := range []string{"run_id: memory-1-1", "event_id=e1", "seq=1", "project_id=project-1", "Remember the tabs rule"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
}

func TestRunOnceProcessesUserMessagesAndAdvancesCursor(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "models.dev.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var modelPrompt string
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		for _, message := range body.Messages {
			if message.Role == "user" {
				modelPrompt = message.Content
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fake\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"done\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fake\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fake\",\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()

	settings := fmt.Sprintf(`{"providers":{"openai-compatible":{"api_key":"test","base_url":"%s/v1"}},"manual_models":[{"backend":"direct","provider":"openai-compatible","model":"fake","name":"Fake","capabilities":{"tools":true}}]}`, modelServer.URL)
	settingsPath := filepath.Join(stateDir, "models.json")
	if err := os.WriteFile(settingsPath, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}

	var cursorBody map[string]any
	var runBody map[string]any
	var sawKinds []string
	hubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer memory-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/hub":
			_, _ = w.Write([]byte(`{"idle":true}`))
		case strings.HasPrefix(r.URL.Path, "/api/cursors/") && r.Method == http.MethodGet:
			http.Error(w, `{"error":{"code":"not_found"}}`, http.StatusNotFound)
		case r.URL.Path == "/api/events":
			sawKinds = r.URL.Query()["kind"]
			_, _ = w.Write([]byte(`{"events":[{"event_id":"e1","session_id":"s1","ts":"2026-01-01T00:00:00Z","actor":"user","kind":"user_message","payload":{"text":"Remember the tabs rule"},"seq":7,"meta":{"project_id":"project-1"}}]}`))
		case strings.HasPrefix(r.URL.Path, "/api/cursors/") && r.Method == http.MethodPut:
			_ = json.NewDecoder(r.Body).Decode(&cursorBody)
			_, _ = w.Write([]byte(`{"cursor":{"name":"memory/global","last_processed_event_id":"e1","seq":7}}`))
		case r.URL.Path == "/api/memory-runs" && r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&runBody)
			_, _ = w.Write([]byte(`{"run":{"seq":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubServer.Close()

	runner, err := New(context.Background(), Config{
		HubURL: hubServer.URL, MemoryToken: "memory-token", Model: "direct:openai-compatible/fake",
		CursorName: "memory/global", Interval: time.Second, OnlyWhenIdle: true,
		WorkDir: filepath.Join(stateDir, "workspace"), StateDir: stateDir, ModelSettingsPath: settingsPath,
	}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	result := runner.RunOnce(context.Background())
	if result.Err != nil {
		t.Fatalf("RunOnce: %v", result.Err)
	}
	if !result.Ran || result.EventCount != 1 || result.RunID != "memory-7-7" {
		t.Fatalf("result = %+v", result)
	}
	if len(sawKinds) != 1 || sawKinds[0] != "user_message" {
		t.Fatalf("kinds = %v", sawKinds)
	}
	if cursorBody["last_processed_event_id"] != "e1" {
		t.Fatalf("cursor body = %v", cursorBody)
	}
	if _, hasExpected := cursorBody["expected_event_id"]; !hasExpected || cursorBody["expected_event_id"] != nil {
		t.Fatalf("cursor body = %v", cursorBody)
	}
	if runBody["status"] != "completed" || runBody["from_seq"] != float64(7) || runBody["to_seq"] != float64(7) {
		t.Fatalf("run body = %v", runBody)
	}
	mu.Lock()
	prompt := modelPrompt
	mu.Unlock()
	if !strings.Contains(prompt, "Remember the tabs rule") {
		t.Fatalf("model prompt = %q", prompt)
	}
}
