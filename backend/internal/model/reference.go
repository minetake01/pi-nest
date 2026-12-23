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

	ProviderAnthropicCompatible = "anthropic-compatible"
)

// CustomEndpoint reports whether a person says where the provider is. Every
// other provider has one known address and takes only an API key.
func CustomEndpoint(provider string) bool {
	return provider == ProviderOpenAICompatible || provider == ProviderAnthropicCompatible
}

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

// ProtocolString is the GUI-facing spelling: backend:provider/model. The
// parser also accepts the canonical backend:provider:model form.
func (r Reference) ProtocolString() string {
	return fmt.Sprintf("%s:%s/%s", r.Backend, r.Provider, r.Model)
}

func ParseReference(value string) (Reference, error) {
	trimmed := strings.TrimSpace(value)
	backendPart, rest, ok := strings.Cut(trimmed, ":")
	if !ok {
		return Reference{}, fmt.Errorf("model reference must be backend:provider:model, got %q", value)
	}
	slash := strings.Index(rest, "/")
	colon := strings.Index(rest, ":")
	var provider, model string
	if slash >= 0 && (colon < 0 || slash < colon) {
		// The existing GUI joins provider and model with a slash. Accept that
		// spelling at the protocol boundary while keeping the backend explicit.
		provider = rest[:slash]
		model = rest[slash+1:]
	} else {
		provider, model, ok = strings.Cut(rest, ":")
		if !ok {
			return Reference{}, fmt.Errorf("model reference must be backend:provider:model, got %q", value)
		}
	}
	ref := Reference{
		Backend:  Backend(backendPart),
		Provider: provider,
		Model:    model,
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
