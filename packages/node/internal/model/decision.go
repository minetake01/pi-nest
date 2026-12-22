package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DecisionClient calls an OpenAI-compatible /decisions endpoint using the
// same provider credentials and backend routing as chat completions. Only
// providers that expose the decisions interface resolve to a client.
type DecisionClient struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
	Headers map[string]string
}

func (f *Factory) DecisionClient(ctx context.Context, reference Reference) (*DecisionClient, error) {
	_ = ctx
	if err := reference.Validate(); err != nil {
		return nil, err
	}
	settings, sidecar := f.current()
	if reference.Backend == BackendSidecar {
		if sidecar == nil || strings.TrimSpace(sidecar.BaseURL) == "" {
			return nil, fmt.Errorf("model %s requires a subscription sidecar, but no sidecar is configured", reference)
		}
		return &DecisionClient{
			BaseURL: strings.TrimRight(sidecar.BaseURL, "/"),
			APIKey:  sidecar.APIKey,
			HTTP:    firstHTTPClient(sidecar.HTTPClient, f.client),
			Headers: sidecar.Headers,
		}, nil
	}
	credential := ProviderCredential{}
	if settings != nil {
		credential = settings.Providers[reference.Provider]
	}
	switch reference.Provider {
	case ProviderOpenAI, ProviderOpenRouter, ProviderOpenCodeGo, ProviderFireworks, ProviderOpenAICompatible:
		baseURL := credential.BaseURL
		if baseURL == "" {
			baseURL = defaultOpenAIBaseURL(reference.Provider)
		}
		if baseURL == "" {
			return nil, fmt.Errorf("provider %q needs a base URL", reference.Provider)
		}
		return &DecisionClient{
			BaseURL: strings.TrimRight(baseURL, "/"),
			APIKey:  credential.APIKey,
			HTTP:    firstHTTPClient(f.client, nil),
			Headers: credential.Headers,
		}, nil
	default:
		return nil, fmt.Errorf("provider %q does not expose the decisions interface", reference.Provider)
	}
}

func (c *DecisionClient) Decide(ctx context.Context, body any) (map[string]any, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/decisions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	for key, value := range c.Headers {
		request.Header.Set(key, value)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("monitor decision request failed: %w", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("monitor decision request failed (%d): %.400s", response.StatusCode, string(payload))
	}
	var result map[string]any
	if err := json.Unmarshal(payload, &result); err != nil {
		return nil, fmt.Errorf("monitor decision returned invalid JSON")
	}
	return result, nil
}
