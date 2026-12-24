package runtime

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

func settingsRuntime(t *testing.T, stateDir string) *Runtime {
	t.Helper()
	rt := New(config.Config{
		StateDir: stateDir, NodeID: "node-1", ApprovalMode: config.ApprovalAutoSafe,
		ModelSettingsPath: filepath.Join(stateDir, "models.json"),
	}, nil)
	rt.models = openModels(t, stateDir, nil)
	if err := rt.loadNodeSettings(); err != nil {
		t.Fatal(err)
	}
	return rt
}

func request(t *testing.T, rt *Runtime, method, params string) (string, error) {
	t.Helper()
	result, err := rt.handleRequest(context.Background(), method, json.RawMessage(params))
	if err != nil {
		return "", err
	}
	return mustJSON(t, result), nil
}

func mustRequest(t *testing.T, rt *Runtime, method, params string) string {
	t.Helper()
	result, err := request(t, rt, method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return result
}

func TestStoredCredentialsAreNeverReturnedAndSurviveAnEditThatOmitsThem(t *testing.T) {
	rt := settingsRuntime(t, t.TempDir())
	view := mustRequest(t, rt, "agent.node_set_provider",
		`{"provider":"openai-compatible","api_key":"sk-secret","base_url":"https://old.example.test/v1","headers":{"X-Team":"team-secret"}}`)
	view += mustRequest(t, rt, "agent.node_set_provider",
		`{"provider":"openai-compatible","base_url":"https://proxy.example.test/v1"}`)
	view += mustRequest(t, rt, "agent.node_settings", `{}`)
	if strings.Contains(view, "secret") {
		t.Fatalf("settings leak a credential: %s", view)
	}
	saved, err := model.LoadSettings(rt.config.ModelSettingsPath)
	if err != nil {
		t.Fatal(err)
	}
	credential := saved.Providers["openai-compatible"]
	if credential.APIKey != "sk-secret" || credential.Headers["X-Team"] != "team-secret" ||
		credential.BaseURL != "https://proxy.example.test/v1" {
		t.Fatalf("credential = %+v", credential)
	}
}

func TestOnlyACustomEndpointTakesMoreThanAnAPIKey(t *testing.T) {
	rt := settingsRuntime(t, t.TempDir())
	for _, params := range []string{
		`{"provider":"opencode-go","api_key":"k","base_url":"https://proxy.example.test/v1"}`,
		`{"provider":"anthropic","api_key":"k","headers":{"X-Team":"a"}}`,
		`{"provider":"anthropic-compatible","api_key":"k"}`,
	} {
		if _, err := request(t, rt, "agent.node_set_provider", params); err == nil {
			t.Fatalf("accepted %s", params)
		}
	}
	mustRequest(t, rt, "agent.node_set_provider", `{"provider":"opencode-go","api_key":"k"}`)
	mustRequest(t, rt, "agent.node_set_provider", `{"provider":"anthropic-compatible","base_url":"http://127.0.0.1:1"}`)
}

func TestAChangedProviderAppliesWithoutARestart(t *testing.T) {
	rt := settingsRuntime(t, t.TempDir())
	const setDefault = `{"model":"direct:openai-compatible/local"}`
	if _, err := request(t, rt, "agent.node_set_defaults", setDefault); err == nil {
		t.Fatal("an unknown model became the default")
	}
	mustRequest(t, rt, "agent.node_set_provider", `{"provider":"openai-compatible","base_url":"http://127.0.0.1:1/v1"}`)
	mustRequest(t, rt, "agent.node_set_manual_model",
		`{"provider":"openai-compatible","model":"local","capabilities":{"tools":true}}`)
	mustRequest(t, rt, "agent.node_set_defaults", setDefault)
	mustRequest(t, rt, "agent.node_remove_provider", `{"provider":"openai-compatible"}`)
	if _, err := request(t, rt, "agent.node_set_defaults", setDefault); err == nil {
		t.Fatal("a removed provider is still usable")
	}
}

func TestAModelNobodyListsCanBeUsedOnceItsProviderIsSetUp(t *testing.T) {
	rt := settingsRuntime(t, t.TempDir())
	mustRequest(t, rt, "agent.node_set_provider", `{"provider":"anthropic","api_key":"k"}`)
	mustRequest(t, rt, "agent.node_set_provider", `{"provider":"openai-compatible","base_url":"http://127.0.0.1:1/v1"}`)
	mustRequest(t, rt, "agent.node_set_defaults", `{"model":"direct:anthropic/unlisted"}`)
	mustRequest(t, rt, "agent.node_update_settings", `{"judge_model":"direct:openai-compatible/unlisted"}`)
	for params, want := range map[string]string{
		`{}`:                  `"connections":[{"id":"direct:anthropic","name":"Anthropic"},{"id":"direct:openai-compatible","name":"OpenAI-compatible"}]`,
		`{"kind":"decision"}`: `"connections":[{"id":"direct:openai-compatible","name":"OpenAI-compatible"}]`,
	} {
		if got := mustRequest(t, rt, "agent.node_models", params); !strings.Contains(got, want) {
			t.Errorf("%s: %s", params, got)
		}
	}
}

func TestSavedNodeSettingsWinOverTheEnvironmentAfterARestart(t *testing.T) {
	stateDir := t.TempDir()
	rt := settingsRuntime(t, stateDir)
	mustRequest(t, rt, "agent.node_update_settings", `{"approval_mode":"supervised"}`)
	restarted := settingsRuntime(t, stateDir)
	if got := restarted.approvalMode(); got != config.ApprovalSupervised {
		t.Fatalf("approval mode = %q", got)
	}
}

func TestInvalidSettingsChangeNothing(t *testing.T) {
	rt := settingsRuntime(t, t.TempDir())
	for _, params := range []string{
		`{"approval_mode":"sometimes"}`,
		`{"approval_mode":"allow_all","session_monitor":{"type":"magic"}}`,
		`{"approval_mode":"allow_all","judge_model":"direct:openai/unknown"}`,
	} {
		if _, err := request(t, rt, "agent.node_update_settings", params); err == nil {
			t.Fatalf("accepted %s", params)
		}
		if got := rt.approvalMode(); got != config.ApprovalAutoSafe {
			t.Fatalf("%s changed the approval mode to %q", params, got)
		}
	}
}
