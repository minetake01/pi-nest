package model

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsLoadManualModelsAndBuildRegistry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	raw := `{
  "providers": {"openai": {"api_key": "sk-test"}},
  "manual_models": [
    {"backend": "direct", "provider": "openai-compatible", "model": "local-1", "name": "Local", "capabilities": {"tools": true, "context_window": 4096}}
  ]
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	registry, err := settings.BuildRegistry(nil)
	if err != nil {
		t.Fatalf("BuildRegistry: %v", err)
	}
	model, err := registry.Resolve(Reference{Backend: BackendDirect, Provider: ProviderOpenAICompatible, Model: "local-1"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if model.Info.Name != "Local" || !model.Info.Capabilities.Tools {
		t.Fatalf("model = %+v", model)
	}
}

func TestSettingsMissingFileIsEmpty(t *testing.T) {
	settings, err := LoadSettings(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if settings.Providers == nil || len(settings.Providers) != 0 {
		t.Fatalf("settings = %+v", settings)
	}
}

func TestFactoryUsesDirectProvidersAndSidecar(t *testing.T) {
	factory := NewFactory(FactoryConfig{
		Settings: &Settings{Providers: map[string]ProviderCredential{
			"openai":    {APIKey: "sk-openai"},
			"anthropic": {APIKey: "sk-ant"},
			"google":    {APIKey: "sk-google"},
		}},
		Sidecar: &SidecarEndpoint{BaseURL: "http://127.0.0.1:9999/v1", APIKey: "sidecar-key"},
	})

	openAI, err := factory.Client(context.Background(), Reference{Backend: BackendDirect, Provider: ProviderOpenAI, Model: "gpt-test"})
	if err != nil {
		t.Fatalf("openai client: %v", err)
	}
	if _, ok := openAI.(*OpenAICompatible); !ok {
		t.Fatalf("openai client = %T", openAI)
	}
	anthropic, err := factory.Client(context.Background(), Reference{Backend: BackendDirect, Provider: ProviderAnthropic, Model: "claude-test"})
	if err != nil {
		t.Fatalf("anthropic client: %v", err)
	}
	if _, ok := anthropic.(*Anthropic); !ok {
		t.Fatalf("anthropic client = %T", anthropic)
	}
	google, err := factory.Client(context.Background(), Reference{Backend: BackendDirect, Provider: ProviderGoogle, Model: "gemini-test"})
	if err != nil {
		t.Fatalf("google client: %v", err)
	}
	if _, ok := google.(*Google); !ok {
		t.Fatalf("google client = %T", google)
	}
	sidecar, err := factory.Client(context.Background(), Reference{Backend: BackendSidecar, Provider: "codex", Model: "gpt-test"})
	if err != nil {
		t.Fatalf("sidecar client: %v", err)
	}
	if _, ok := sidecar.(*OpenAICompatible); !ok {
		t.Fatalf("sidecar client = %T", sidecar)
	}
}

func TestFactoryFailsClosedWhenBackendCredentialsAreMissing(t *testing.T) {
	factory := NewFactory(FactoryConfig{Settings: &Settings{Providers: map[string]ProviderCredential{}}})
	if _, err := factory.Client(context.Background(), Reference{Backend: BackendDirect, Provider: ProviderOpenAI, Model: "gpt-test"}); err == nil || !strings.Contains(err.Error(), "API キー") {
		t.Fatalf("openai error = %v", err)
	}
	if _, err := factory.Client(context.Background(), Reference{Backend: BackendSidecar, Provider: "codex", Model: "gpt-test"}); err == nil || !strings.Contains(err.Error(), "CLIProxyAPI") {
		t.Fatalf("sidecar error = %v", err)
	}
	if _, err := factory.Client(context.Background(), Reference{Backend: BackendDirect, Provider: ProviderOpenAICompatible, Model: "local"}); err == nil || !strings.Contains(err.Error(), "ベース URL") {
		t.Fatalf("custom error = %v", err)
	}
}
