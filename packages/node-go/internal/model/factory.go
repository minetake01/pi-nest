package model

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

type SidecarEndpoint struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	Headers    map[string]string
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
	f.sidecar = endpoint
}

func (f *Factory) Client(ctx context.Context, reference Reference) (Client, error) {
	if err := reference.Validate(); err != nil {
		return nil, err
	}
	if reference.Backend == BackendSidecar {
		if f.sidecar == nil || strings.TrimSpace(f.sidecar.BaseURL) == "" {
			return nil, fmt.Errorf("model %s requires a subscription sidecar, but no sidecar is configured", reference)
		}
		client, err := NewOpenAICompatible(OpenAICompatibleConfig{
			BaseURL:    f.sidecar.BaseURL,
			APIKey:     f.sidecar.APIKey,
			HTTPClient: firstHTTPClient(f.sidecar.HTTPClient, f.client),
			Headers:    f.sidecar.Headers,
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	}

	credential := ProviderCredential{}
	if f.settings != nil {
		credential = f.settings.Providers[reference.Provider]
	}
	httpClient := firstHTTPClient(f.client, nil)

	switch reference.Provider {
	case ProviderOpenAI, ProviderOpenRouter, ProviderOpenCodeGo, ProviderFireworks, ProviderOpenAICompatible:
		baseURL := credential.BaseURL
		if baseURL == "" {
			baseURL = defaultOpenAIBaseURL(reference.Provider)
		}
		if baseURL == "" {
			return nil, fmt.Errorf("provider %q needs a base URL", reference.Provider)
		}
		if reference.Provider != ProviderOpenAICompatible && strings.TrimSpace(credential.APIKey) == "" {
			return nil, fmt.Errorf("provider %q has no API key", reference.Provider)
		}
		client, err := NewOpenAICompatible(OpenAICompatibleConfig{
			BaseURL:    baseURL,
			APIKey:     credential.APIKey,
			HTTPClient: httpClient,
			Headers:    credential.Headers,
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	case ProviderAnthropic:
		if strings.TrimSpace(credential.APIKey) == "" {
			return nil, fmt.Errorf("provider %q has no API key", reference.Provider)
		}
		client, err := NewAnthropic(AnthropicConfig{
			BaseURL:    credential.BaseURL,
			APIKey:     credential.APIKey,
			HTTPClient: httpClient,
			Headers:    credential.Headers,
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	case ProviderGoogle:
		if strings.TrimSpace(credential.APIKey) == "" {
			return nil, fmt.Errorf("provider %q has no API key", reference.Provider)
		}
		headers := http.Header{}
		for key, value := range credential.Headers {
			headers.Set(key, value)
		}
		client, err := NewGoogle(ctx, GoogleConfig{
			APIKey:     credential.APIKey,
			BaseURL:    credential.BaseURL,
			HTTPClient: httpClient,
			Headers:    headers,
		})
		if err != nil {
			return nil, err
		}
		return client, nil
	default:
		return nil, fmt.Errorf("provider %q is not a direct model provider", reference.Provider)
	}
}

func defaultOpenAIBaseURL(provider string) string {
	switch provider {
	case ProviderOpenAI:
		return "https://api.openai.com/v1"
	case ProviderOpenRouter:
		return "https://openrouter.ai/api/v1"
	case ProviderOpenCodeGo:
		return "https://opencode.ai/inference/go/openai/v1"
	case ProviderFireworks:
		return "https://api.fireworks.ai/inference/v1"
	default:
		return ""
	}
}

func firstHTTPClient(values ...*http.Client) *http.Client {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}
