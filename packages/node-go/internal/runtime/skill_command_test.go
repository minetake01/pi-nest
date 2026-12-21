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
	"github.com/minetake01/pi-nest/node-go/internal/snapshot"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
)

func TestSkillCommandSendsOriginalTextAndBodyInOneRequest(t *testing.T) {
	hubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/events" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubServer.Close()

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
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-test\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-test\",\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1,\"total_tokens\":6}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()

	stateDir := t.TempDir()
	skillDir := filepath.Join(stateDir, "skills", "review")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: review\ndescription: Review changes\n---\nInspect the diff and report issues."
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skill), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		HubURL: hubServer.URL, HubToken: "token", NodeID: "node-1",
		HostOS: config.DetectHostOS(runtime.GOOS), StateDir: stateDir,
		ApprovalMode: config.ApprovalAllowAll, ModelSettingsPath: filepath.Join(stateDir, "models.json"),
		ModelsDevURL: "https://models.dev/api.json",
	}
	rt := New(cfg, nil)
	rt.client = hub.NewClient(hubServer.URL, "token", hubServer.Client())
	var err error
	if rt.snapshots, err = snapshot.Open(filepath.Join(stateDir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	if rt.sessions, err = agent.OpenSessionStore(filepath.Join(stateDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	rt.settings = &model.Settings{
		Providers: map[string]model.ProviderCredential{"openai": {APIKey: "sk-test", BaseURL: modelServer.URL + "/v1"}},
		ManualModels: []model.ManualModel{{
			Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test", Name: "GPT Test",
			Capabilities: model.Capabilities{Tools: true},
		}},
	}
	if rt.registry, err = rt.settings.BuildRegistry(nil); err != nil {
		t.Fatal(err)
	}
	rt.factory = model.NewFactory(model.FactoryConfig{Settings: rt.settings})
	rt.toolbox = tools.NewRegistry()
	rt.projects = project.NewResolver(rt.client, filepath.Join(stateDir, "projects.json"))
	rt.nodeCfg = nodeSettings{ThinkingLevel: "medium"}

	created, err := rt.handleRequest(context.Background(), "agent.session_create", json.RawMessage(`{"model":"direct:openai/gpt-test"}`))
	if err != nil {
		t.Fatalf("session_create: %v", err)
	}
	sessionID := created.(map[string]any)["session_id"].(string)
	prompt := fmt.Sprintf(`{"session_id":%q,"blocks":[{"type":"text","text":"/review focus on auth"}]}`, sessionID)
	result, err := rt.handleRequest(context.Background(), "agent.session_prompt", json.RawMessage(prompt))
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
	raw, _ := json.Marshal(requests[0])
	text := string(raw)
	if !strings.Contains(text, "/review focus on auth") {
		t.Fatalf("original command missing from request: %s", text)
	}
	if !strings.Contains(text, "Inspect the diff and report issues.") {
		t.Fatalf("expanded skill body missing from request: %s", text)
	}
}
