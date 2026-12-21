package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pi-nest/node-go/internal/agent"
	"github.com/minetake01/pi-nest/node-go/internal/config"
	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/project"
	"github.com/minetake01/pi-nest/node-go/internal/sidecar"
	"github.com/minetake01/pi-nest/node-go/internal/skills"
	"github.com/minetake01/pi-nest/node-go/internal/snapshot"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
)

func TestRuntimeSessionCreatePromptAndModels(t *testing.T) {
	var hubMu sync.Mutex
	events := make([]hub.CanonicalEvent, 0)
	hubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/events" && r.Method == http.MethodPost:
			var event hub.CanonicalEvent
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			hubMu.Lock()
			events = append(events, event)
			hubMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/projects" && r.Method == http.MethodPost:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"project":{"project_id":"project-1","name":"workspace","aliases":[],"created_at":"2026-12-21T00:00:00Z"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubServer.Close()

	var modelRequests sync.Map
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if messages, ok := payload["messages"].([]any); ok {
			modelRequests.Store("messages", messages)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		chunks := []string{
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`,
		}
		for _, chunk := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()

	stateDir := t.TempDir()
	cfg := config.Config{
		HubURL:            hubServer.URL,
		HubToken:          "token",
		NodeID:            "node-1",
		HostOS:            config.DetectHostOS(runtime.GOOS),
		StateDir:          stateDir,
		ApprovalMode:      config.ApprovalAllowAll,
		ModelSettingsPath: filepath.Join(stateDir, "models.json"),
		ModelsDevURL:      "https://models.dev/api.json",
	}
	rt := New(cfg, nil)
	rt.client = hub.NewClient(hubServer.URL, "token", hubServer.Client())
	var err error
	rt.snapshots, err = snapshot.Open(filepath.Join(stateDir, "snapshots"))
	if err != nil {
		t.Fatal(err)
	}
	rt.sessions, err = agent.OpenSessionStore(filepath.Join(stateDir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	rt.settings = &model.Settings{
		Providers: map[string]model.ProviderCredential{
			"openai": {APIKey: "sk-test", BaseURL: modelServer.URL + "/v1"},
		},
		ManualModels: []model.ManualModel{{
			Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test", Name: "GPT Test",
			Capabilities: model.Capabilities{Tools: true, Thinking: true, ContextWindow: 128000},
		}},
	}
	rt.registry, err = rt.settings.BuildRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.factory = model.NewFactory(model.FactoryConfig{Settings: rt.settings})
	shell, err := tools.NewShellTool(tools.ShellNameForOS(runtime.GOOS))
	if err != nil {
		t.Fatal(err)
	}
	rt.toolbox = tools.NewRegistry(tools.ReadTool{}, tools.WriteTool{}, tools.EditTool{}, shell)
	rt.projects = project.NewResolver(rt.client, filepath.Join(stateDir, "projects.json"))
	rt.nodeCfg = nodeSettings{ThinkingLevel: "medium"}

	defaults, err := rt.handleRequest(context.Background(), "agent.node_set_defaults", json.RawMessage(`{"model":"direct:openai/gpt-test","thinking_level":"high"}`))
	if err != nil {
		t.Fatalf("set defaults: %v", err)
	}
	defaultsMap, _ := defaults.(map[string]any)
	if defaultsMap["provider"] != "direct:openai" || defaultsMap["model"] != "gpt-test" || defaultsMap["thinking_level"] != "high" {
		t.Fatalf("defaults = %+v", defaultsMap)
	}

	listed, err := rt.handleRequest(context.Background(), "agent.node_models", nil)
	if err != nil {
		t.Fatalf("node models: %v", err)
	}
	listing, _ := listed.(map[string]any)
	if len(listing["models"].([]map[string]any)) == 0 {
		t.Fatalf("models = %+v", listing["models"])
	}
	if listing["defaults"].(map[string]any)["model"] != "gpt-test" {
		t.Fatalf("defaults = %+v", listing["defaults"])
	}

	cwd := t.TempDir()
	created, err := rt.handleRequest(context.Background(), "agent.session_create", json.RawMessage(mustJSON(t, map[string]any{"cwd": cwd})))
	if err != nil {
		t.Fatalf("session create: %v", err)
	}
	createdMap := created.(map[string]any)
	sessionID := createdMap["session_id"].(string)
	projectID, _ := createdMap["project_id"].(*string)
	if projectID == nil || *projectID != "project-1" || createdMap["cwd"] != cwd {
		t.Fatalf("created = %+v", createdMap)
	}
	if len(createdMap["available_commands"].([]skills.Command)) == 0 {
		t.Fatal("no slash commands returned")
	}

	result, err := rt.handleRequest(context.Background(), "agent.session_prompt", json.RawMessage(mustJSON(t, map[string]any{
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
	if len(loaded.Messages) != 2 || loaded.Status != "idle" {
		t.Fatalf("session = %+v", loaded)
	}
	if loaded.Messages[1].Content[0].Text != "hello" {
		t.Fatalf("assistant message = %+v", loaded.Messages[1])
	}

	hubMu.Lock()
	defer hubMu.Unlock()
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
	name, args, ok := parseSlashCommand("/review the diff")
	if !ok || name != "review" || args != "the diff" {
		t.Fatalf("parseSlashCommand = %q %q %v", name, args, ok)
	}
	if _, _, ok := parseSlashCommand("hello /review"); ok {
		t.Fatal("ordinary message parsed as command")
	}
}

func TestSidecarStatusReportsNotInstalled(t *testing.T) {
	rt := New(config.Config{StateDir: t.TempDir()}, nil)
	rt.sidecar = sidecar.NewManager(filepath.Join(rt.config.StateDir, "sidecar"))
	result, err := rt.handleRequest(context.Background(), "agent.sidecar_status", nil)
	if err != nil {
		t.Fatalf("sidecar_status: %v", err)
	}
	status := result.(map[string]any)
	if status["installed"] != false || status["running"] != false {
		t.Fatalf("status = %+v", status)
	}
	if _, err := rt.handleRequest(context.Background(), "agent.sidecar_oauth_start", json.RawMessage(`{"provider":"codex"}`)); err == nil {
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

var _ = os.Getenv
