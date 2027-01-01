package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/config"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/modelhost"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
)

func TestRuntimeSessionCreatePromptAndModels(t *testing.T) {
	var modelRequests sync.Map
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if messages, ok := payload["messages"].([]any); ok {
			modelRequests.Store("messages", messages)
		}
		answerText(w, "hello")
	}))
	defer modelServer.Close()

	rt := newNode(t, modelServer.URL)

	defaults, err := rt.handleRequest(context.Background(), "nodes.set_defaults", json.RawMessage(`{"model":"direct:openai-compatible/gpt-test","thinking_level":"high"}`))
	if err != nil {
		t.Fatalf("set defaults: %v", err)
	}
	defaultsMap, _ := defaults.(map[string]any)
	if defaultsMap["provider"] != "direct:openai-compatible" || defaultsMap["model"] != "gpt-test" || defaultsMap["thinking_level"] != "high" {
		t.Fatalf("defaults = %+v", defaultsMap)
	}

	listed, err := rt.handleRequest(context.Background(), "nodes.models", nil)
	if err != nil {
		t.Fatalf("node models: %v", err)
	}
	listing, _ := listed.(map[string]any)
	if len(listing["models"].([]modelhost.Entry)) == 0 {
		t.Fatalf("models = %+v", listing["models"])
	}
	if listing["defaults"].(map[string]any)["model"] != "gpt-test" {
		t.Fatalf("defaults = %+v", listing["defaults"])
	}

	cwd := t.TempDir()
	created, err := rt.handleRequest(context.Background(), "sessions.create", json.RawMessage(mustJSON(t, map[string]any{"local_path": cwd})))
	if err != nil {
		t.Fatalf("session create: %v", err)
	}
	createdMap := created.(map[string]any)
	sessionID := createdMap["session_id"].(string)
	projectID, _ := createdMap["project_id"].(*string)
	if projectID == nil || createdMap["cwd"] != cwd {
		t.Fatalf("created = %+v", createdMap)
	}
	request := func(method string, params map[string]any) any {
		t.Helper()
		params["session_id"] = sessionID
		result, err := rt.handleRequest(context.Background(), method, json.RawMessage(mustJSON(t, params)))
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return result
	}
	if got := request("sessions.get_config", map[string]any{}); got != (runConfig{testModel, "high"}) {
		t.Fatalf("a new session runs with %+v", got)
	}
	if got := request("sessions.set_config", map[string]any{"thinking_level": "low"}); got != (runConfig{testModel, "low"}) {
		t.Fatalf("after the change: %+v", got)
	}

	result, err := rt.handleRequest(context.Background(), "sessions.prompt", json.RawMessage(mustJSON(t, map[string]any{
		"session_id": sessionID,
		"blocks":     []map[string]string{{"type": "text", "text": "hello"}},
	})))
	if err != nil {
		t.Fatalf("session prompt: %v", err)
	}
	if result.(map[string]any)["stop_reason"] != "end_turn" {
		t.Fatalf("result = %+v", result)
	}

	loaded, err := rt.sessions.Load(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 || rt.live.Status(sessionID) != domain.SessionIdle {
		t.Fatalf("session = %+v", loaded)
	}
	if loaded.Messages[1].Content[0].Text != "hello" {
		t.Fatalf("assistant message = %+v", loaded.Messages[1])
	}

	events, err := rt.recordDB.ReadEvents(context.Background(), recorddb.EventQuery{SessionID: &sessionID})
	if err != nil {
		t.Fatal(err)
	}
	kinds := make([]string, 0, len(events))
	for _, event := range events {
		kinds = append(kinds, event.Kind)
	}
	joined := strings.Join(kinds, ",")
	for _, want := range []string{"user_message", "assistant_message", "turn_usage"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("events %s missing %s", joined, want)
		}
	}
}

func TestSlashCommandParsing(t *testing.T) {
	if name, ok := slashCommand(" /review\nthe diff"); !ok || name != "review" {
		t.Fatalf("command = %q %v", name, ok)
	}
	for _, text := range []string{"hello /review", "/", "/ review", ""} {
		if name, ok := slashCommand(text); ok {
			t.Errorf("%q was taken for the command %q", text, name)
		}
	}
}

func TestSidecarStatusReportsNotInstalled(t *testing.T) {
	rt := New(config.Config{StateDir: t.TempDir()}, nil)
	rt.models = openModels(t, rt.config.StateDir, nil)
	result, err := rt.handleRequest(context.Background(), "nodes.sidecar_status", nil)
	if err != nil {
		t.Fatalf("sidecar_status: %v", err)
	}
	status := result.(modelhost.SidecarStatus)
	if status.Version != "" || status.Running {
		t.Fatalf("status = %+v", status)
	}
	if _, err := rt.handleRequest(context.Background(), "nodes.sidecar_oauth_start", json.RawMessage(`{"provider":"codex"}`)); err == nil {
		t.Fatal("OAuth start succeeded without a running sidecar")
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
