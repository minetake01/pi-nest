package model

import (
	"fmt"
	"strings"
)

type Backend string

const (
	BackendDirect  Backend = "direct"
	BackendSidecar Backend = "sidecar"
)

const (
	ProviderOpenAI           = "openai"
	ProviderAnthropic        = "anthropic"
	ProviderGoogle           = "google"
	ProviderOpenRouter       = "openrouter"
	ProviderOpenAICompatible = "openai-compatible"
	ProviderOpenCodeGo       = "opencode-go"
	ProviderFireworks        = "fireworks"
)

// Reference is the node's provider-independent model identity:
// backend + provider + model. The backend decides whether the node talks to
// the provider directly or through the subscription sidecar.
type Reference struct {
	Backend  Backend `json:"backend"`
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
}

func (r Reference) String() string {
	return fmt.Sprintf("%s:%s:%s", r.Backend, r.Provider, r.Model)
}

func ParseReference(value string) (Reference, error) {
	parts := strings.SplitN(strings.TrimSpace(value), ":", 3)
	if len(parts) != 3 {
		return Reference{}, fmt.Errorf("model reference must be backend:provider:model, got %q", value)
	}
	ref := Reference{
		Backend:  Backend(parts[0]),
		Provider: parts[1],
		Model:    parts[2],
	}
	if err := ref.Validate(); err != nil {
		return Reference{}, err
	}
	return ref, nil
}

func (r Reference) Validate() error {
	if r.Backend != BackendDirect && r.Backend != BackendSidecar {
		return fmt.Errorf("model backend must be direct or sidecar, got %q", r.Backend)
	}
	if strings.TrimSpace(r.Provider) == "" {
		return fmt.Errorf("model provider is required")
	}
	if strings.TrimSpace(r.Model) == "" {
		return fmt.Errorf("model id is required")
	}
	return nil
}

// CatalogProviderID maps PiNest provider ids to the provider ids used by
// models.dev. A provider that has no mapping must supply a manual model
// definition instead of silently borrowing another provider's metadata.
func CatalogProviderID(provider string) (string, bool) {
	switch provider {
	case ProviderOpenAI, ProviderAnthropic, ProviderGoogle, ProviderOpenRouter, ProviderOpenCodeGo:
		return provider, true
	case ProviderFireworks:
		return "fireworks-ai", true
	default:
		return "", false
	}
}
