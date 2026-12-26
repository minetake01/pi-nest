package model

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

type SidecarEndpoint struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	Headers    map[string]string
	// SessionHeader and AccountOf are how the sidecar is told the conversation
	// of a call and says which login answered it.
	SessionHeader string
	AccountOf     func(http.Header) string
}

type FactoryConfig struct {
	Settings   *Settings
	Sidecar    *SidecarEndpoint
	HTTPClient *http.Client
}

// Factory turns a model reference into the provider client that owns its
// transport. The backend is checked before credentials so a sidecar model can
// never silently fall back to a direct provider with the same provider id.
type Factory struct {
	mu       sync.RWMutex
	settings *Settings
	sidecar  *SidecarEndpoint
	client   *http.Client
}

func NewFactory(config FactoryConfig) *Factory {
	return &Factory{
		settings: config.Settings,
		sidecar:  config.Sidecar,
		client:   config.HTTPClient,
	}
}

// SetSidecar attaches the running sidecar endpoint. It is called after the
// node starts the optional sidecar; a missing endpoint means sidecar models
// are unavailable rather than routed to a direct provider.
func (f *Factory) SetSidecar(endpoint *SidecarEndpoint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sidecar = endpoint
}

// SetSettings swaps the credentials used by clients created from now on. The
// caller must not modify the settings afterwards.
func (f *Factory) SetSettings(settings *Settings) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = settings
}

func (f *Factory) current() (*Settings, *SidecarEndpoint) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.settings, f.sidecar
}

func (f *Factory) Client(ctx context.Context, reference Reference) (Client, error) {
	if err := reference.Validate(); err != nil {
		return nil, err
	}
	settings, sidecar := f.current()
	if reference.Backend == BackendSidecar {
		if sidecar == nil || strings.TrimSpace(sidecar.BaseURL) == "" {
			return nil, fmt.Errorf("model %s requires a subscription sidecar, but no sidecar is configured", reference)
		}
		client, err := NewOpenAICompatible(OpenAICompatibleConfig{
			BaseURL:         sidecar.BaseURL,
			APIKey:          sidecar.APIKey,
			HTTPClient:      firstHTTPClient(sidecar.HTTPClient, f.client),
			Headers:         sidecar.Headers,
			SessionHeader:   sidecar.SessionHeader,
			AccountOf:       sidecar.AccountOf,
			ReasoningReplay: f.replaysReasoning(settings, reference),
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	}

	credential, err := connection(settings, reference.Provider)
	if err != nil {
		return nil, err
	}
	switch reference.Provider {
	case ProviderAnthropic, ProviderAnthropicCompatible:
		client, err := NewAnthropic(AnthropicConfig{
			BaseURL:    credential.BaseURL,
			APIKey:     credential.APIKey,
			HTTPClient: f.client,
			Headers:    credential.Headers,
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	case ProviderGoogle:
		client, err := NewGoogle(ctx, GoogleConfig{
			APIKey:     credential.APIKey,
			BaseURL:    credential.BaseURL,
			HTTPClient: f.client,
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	default:
		config := OpenAICompatibleConfig{
			BaseURL:         credential.BaseURL,
			APIKey:          credential.APIKey,
			HTTPClient:      f.client,
			Headers:         credential.Headers,
			ReasoningReplay: f.replaysReasoning(settings, reference),
		}
		if reference.Provider == ProviderOpenCodeGo {
			config.SessionHeader = "x-opencode-session"
		}
		client, err := NewOpenAICompatible(config)
		if err != nil {
			return nil, err
		}
		return client, nil
	}
}

// replaysReasoning says whether the model takes its earlier thinking back. A
// model defined by hand can refuse it; the catalog has no word for it.
func (f *Factory) replaysReasoning(settings *Settings, reference Reference) *bool {
	if settings == nil {
		return nil
	}
	for _, manual := range settings.ManualModels {
		if manual.Backend == reference.Backend && manual.Provider == reference.Provider && manual.Model == reference.Model {
			return manual.Capabilities.ReasoningReplay
		}
	}
	return nil
}

var fixedBaseURLs = map[string]string{
	ProviderOpenAI:     "https://api.openai.com/v1",
	ProviderAnthropic:  "https://api.anthropic.com",
	ProviderGoogle:     "https://generativelanguage.googleapis.com/",
	ProviderOpenRouter: "https://openrouter.ai/api/v1",
	ProviderOpenCodeGo: "https://opencode.ai/inference/go/openai/v1",
	ProviderFireworks:  "https://api.fireworks.ai/inference/v1",
}

// connection returns what it takes to call a direct provider, with the base URL
// always filled in.
func connection(settings *Settings, provider string) (ProviderCredential, error) {
	credential := ProviderCredential{}
	if settings != nil {
		credential = settings.Providers[provider]
	}
	if CustomEndpoint(provider) {
		if credential.BaseURL == "" {
			return ProviderCredential{}, fmt.Errorf("provider %q needs a base URL", provider)
		}
		return credential, nil
	}
	baseURL, ok := fixedBaseURLs[provider]
	if !ok {
		return ProviderCredential{}, fmt.Errorf("provider %q is not a direct model provider", provider)
	}
	if credential.BaseURL != "" || len(credential.Headers) > 0 {
		// The key may belong to that other address, so it is not sent to the
		// provider's own one.
		return ProviderCredential{}, fmt.Errorf("provider %q takes only an API key; save the key again, or use a compatible provider for another endpoint", provider)
	}
	if strings.TrimSpace(credential.APIKey) == "" {
		return ProviderCredential{}, fmt.Errorf("provider %q has no API key", provider)
	}
	credential.BaseURL = baseURL
	if provider == ProviderOpenCodeGo {
		// OpenCode Go asks clients not to call under an SDK's name.
		credential.Headers = map[string]string{"User-Agent": "pi-nest"}
	}
	return credential, nil
}

func firstHTTPClient(values ...*http.Client) *http.Client {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}
