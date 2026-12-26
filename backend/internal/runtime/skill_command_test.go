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

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/project"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

func TestSkillCommandSendsOriginalTextAndBodyInOneRequest(t *testing.T) {
	var said []string
	hubServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/events" && r.Method == http.MethodPost:
			var event struct {
				Kind    string
				Payload struct{ Text string }
			}
			_ = json.NewDecoder(r.Body).Decode(&event)
			if event.Kind == "user_message" {
				said = append(said, event.Payload.Text)
			}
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
		HubURL: hubServer.URL, NodeID: "node-1",
		HostOS: config.DetectHostOS(runtime.GOOS), StateDir: stateDir,
		ApprovalMode: config.ApprovalAllowAll, ModelSettingsPath: filepath.Join(stateDir, "models.json"),
		ModelsDevURL: "https://models.dev/api.json",
	}
	rt := New(cfg, nil)
	rt.client = hubclient.NewClient(hubServer.URL, hubServer.Client())
	var err error
	if rt.snapshots, err = snapshot.Open(filepath.Join(stateDir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	if rt.sessions, err = agent.OpenSessionStore(filepath.Join(stateDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	rt.models = openModels(t, stateDir, &model.Settings{
		Providers: map[string]model.ProviderCredential{"openai-compatible": {APIKey: "sk-test", BaseURL: modelServer.URL + "/v1"}},
		ManualModels: []model.ManualModel{{
			Backend: model.BackendDirect, Provider: model.ProviderOpenAICompatible, Model: "gpt-test", Name: "GPT Test",
			Capabilities: model.Capabilities{Tools: true},
		}},
	})
	rt.toolbox = tools.NewRegistry()
	rt.projects = project.NewResolver(rt.client, filepath.Join(stateDir, "projects.json"))
	rt.nodeCfg = nodeSettings{ThinkingLevel: "medium"}

	created, err := rt.handleRequest(context.Background(), "agent.session_create", json.RawMessage(`{"model":"direct:openai-compatible/gpt-test"}`))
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
	text := fmt.Sprint(requests[0]...)
	command := strings.Index(text, "/review focus on auth")
	body := strings.Index(text, "<skill name=\"review\" path=\""+filepath.Join(skillDir, "SKILL.md")+"\">\nInspect the diff and report issues.\n</skill>")
	if command < 0 || body < command {
		t.Fatalf("the command and then the skill are not in the request: %s", text)
	}
	if len(said) != 1 || said[0] != "/review focus on auth" {
		t.Fatalf("recorded as said by the user: %q", said)
	}
}
