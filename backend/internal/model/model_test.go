package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseReference(t *testing.T) {
	ref, err := ParseReference("direct:openai/gpt-4o")
	if err != nil {
		t.Fatalf("ParseReference: %v", err)
	}
	if ref.Backend != BackendDirect || ref.Provider != ProviderOpenAI || ref.Model != "gpt-4o" {
		t.Fatalf("reference = %+v", ref)
	}
	if ref.String() != "direct:openai/gpt-4o" {
		t.Fatalf("String = %q", ref.String())
	}
}

func TestParseReferenceKeepsColonsInModelID(t *testing.T) {
	ref, err := ParseReference("sidecar:codex/vendor/gpt-5:thinking")
	if err != nil {
		t.Fatalf("ParseReference: %v", err)
	}
	if ref.Model != "vendor/gpt-5:thinking" {
		t.Fatalf("Model = %q", ref.Model)
	}
}

func TestParseReferenceRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{"", "openai/gpt-4o", "direct:openai:gpt-4o", "other:openai/gpt-4o", "direct:/gpt-4o", "direct:openai/"} {
		if _, err := ParseReference(value); err == nil {
			t.Fatalf("ParseReference(%q) succeeded", value)
		}
	}
}

const catalogFixture = `{
  "openai": {
    "id": "openai",
    "name": "OpenAI",
    "models": {
      "gpt-4o": {
        "id": "gpt-4o",
        "name": "GPT-4o",
        "description": "A model",
        "attachment": true,
        "reasoning": false,
        "tool_call": true,
        "modalities": {"input": ["text", "image"], "output": ["text"]},
        "limit": {"context": 128000, "output": 16384}
      }
    }
  },
  "fireworks-ai": {
    "id": "fireworks-ai",
    "name": "Fireworks AI",
    "models": {
      "accounts/fireworks/models/deepseek-v3": {
        "id": "accounts/fireworks/models/deepseek-v3",
        "name": "DeepSeek V3",
        "reasoning": true,
        "tool_call": false,
        "modalities": {"input": ["text"], "output": ["text"]},
        "limit": {"context": 64000, "output": 8000}
      }
    }
  }
}`

func TestParseCatalogReadsCapabilities(t *testing.T) {
	cat, err := ParseCatalog([]byte(catalogFixture))
	if err != nil {
		t.Fatalf("ParseCatalog: %v", err)
	}
	info, ok := cat.Lookup("openai", "gpt-4o")
	if !ok {
		t.Fatal("gpt-4o not found")
	}
	if !info.Capabilities.Tools || !info.Capabilities.Images || info.Capabilities.Thinking {
		t.Fatalf("capabilities = %+v", info.Capabilities)
	}
	if info.Capabilities.ContextWindow != 128000 || info.Capabilities.MaxOutputTokens != 16384 {
		t.Fatalf("limits = %+v", info.Capabilities)
	}
}

func TestRegistryResolvesCatalogAndManualModels(t *testing.T) {
	cat, err := ParseCatalog([]byte(catalogFixture))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(cat)

	fireworks, err := registry.Resolve(Reference{Backend: BackendDirect, Provider: ProviderFireworks, Model: "accounts/fireworks/models/deepseek-v3"})
	if err != nil {
		t.Fatalf("resolve fireworks: %v", err)
	}
	if !fireworks.Info.Capabilities.Thinking {
		t.Fatalf("fireworks capabilities = %+v", fireworks.Info.Capabilities)
	}

	custom := Reference{Backend: BackendDirect, Provider: ProviderOpenAICompatible, Model: "my-model"}
	if _, err := registry.Resolve(custom); err == nil {
		t.Fatal("unmapped provider resolved without a manual model")
	}
	if err := registry.AddManual(custom, ModelInfo{
		Capabilities: Capabilities{Tools: true, ContextWindow: 32000},
	}); err != nil {
		t.Fatalf("AddManual: %v", err)
	}
	resolved, err := registry.Resolve(custom)
	if err != nil {
		t.Fatalf("resolve manual: %v", err)
	}
	if resolved.Info.Name != "my-model" || !resolved.Info.Capabilities.Tools {
		t.Fatalf("manual model = %+v", resolved.Info)
	}
}

func TestCatalogCanBeLoadedFromFileAndHTTP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.dev.json")
	if err := os.WriteFile(path, []byte(catalogFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCatalogFile(path); err != nil {
		t.Fatalf("LoadCatalogFile: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(catalogFixture))
	}))
	defer server.Close()
	if _, err := FetchCatalog(context.Background(), server.URL+"/api.json", server.Client()); err != nil {
		t.Fatalf("FetchCatalog: %v", err)
	}
}

func TestFetchCatalogRejectsNonSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	}))
	defer server.Close()
	if _, err := FetchCatalog(context.Background(), server.URL, server.Client()); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("FetchCatalog error = %v", err)
	}
}
