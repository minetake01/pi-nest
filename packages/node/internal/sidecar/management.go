package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Management talks to CLIProxyAPI's v8 management API on the sidecar's
// loopback listener. The key never leaves the node.
type Management struct {
	Process *Process
	Client  *http.Client
}

func (m *Management) httpClient() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return &http.Client{}
}

func (m *Management) call(ctx context.Context, method, path string, body any) (map[string]any, error) {
	if m == nil || m.Process == nil {
		return nil, fmt.Errorf("sidecar is not running")
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, m.Process.BaseURL+"/v8/management"+path, reader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+m.Process.ManagementKey)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := m.httpClient().Do(request)
	if err != nil {
		return nil, fmt.Errorf("sidecar management %s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &result); err != nil {
			return nil, fmt.Errorf("parse sidecar management response: %w", err)
		}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := fmt.Sprintf("HTTP %d", response.StatusCode)
		if value, ok := result["error"].(string); ok && value != "" {
			message = value
		}
		return result, fmt.Errorf("sidecar management %s %s: %s", method, path, message)
	}
	return result, nil
}

type OAuthStart struct {
	URL   string
	State string
}

// StartOAuth asks CLIProxyAPI to begin the provider's normal OAuth flow. The
// returned URL is opened in the GUI's browser and the redirect URL is later
// passed back through CompleteOAuth.
func (m *Management) StartOAuth(ctx context.Context, provider string) (OAuthStart, error) {
	result, err := m.call(ctx, http.MethodPost, "/oauth/auth-url?provider="+url.QueryEscape(provider), nil)
	if err != nil {
		return OAuthStart{}, err
	}
	start := OAuthStart{URL: firstString(result, "url", "auth_url", "authorization_url"), State: firstString(result, "state")}
	if start.URL == "" {
		return OAuthStart{}, fmt.Errorf("sidecar did not return an authorization URL")
	}
	if start.State == "" {
		// The state may be inside the URL's query.
		if parsed, err := url.Parse(start.URL); err == nil {
			start.State = parsed.Query().Get("state")
		}
	}
	return start, nil
}

func (m *Management) OAuthStatus(ctx context.Context, state string) (map[string]any, error) {
	return m.call(ctx, http.MethodGet, "/oauth/status?state="+url.QueryEscape(state), nil)
}

// CompleteOAuth passes the redirect URL the browser landed on back to
// CLIProxyAPI. Only the URL (which carries the authorization code) crosses the
// GUI/Hub boundary; tokens stay in the sidecar.
func (m *Management) CompleteOAuth(ctx context.Context, redirectURL string) (map[string]any, error) {
	return m.call(ctx, http.MethodPost, "/oauth/callback", map[string]string{"redirect_url": redirectURL})
}

func (m *Management) CancelOAuth(ctx context.Context, state string) error {
	_, err := m.call(ctx, http.MethodDelete, "/oauth/session?state="+url.QueryEscape(state), nil)
	return err
}

func (m *Management) Credentials(ctx context.Context) (json.RawMessage, error) {
	result, err := m.call(ctx, http.MethodGet, "/credentials", nil)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func firstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
