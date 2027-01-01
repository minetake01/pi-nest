package model

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type refusingTransport struct{ seen *http.Request }

func (r *refusingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	r.seen = request
	return &http.Response{
		StatusCode: http.StatusBadRequest, Request: request,
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"Refused","message":"the exact reason"}}`)),
	}, nil
}

func callWith(t *testing.T, provider string, credential ProviderCredential, sessionID string) (*http.Request, error) {
	t.Helper()
	transport := &refusingTransport{}
	factory := NewFactory(FactoryConfig{
		Settings:   &Settings{Providers: map[string]ProviderCredential{provider: credential}},
		HTTPClient: &http.Client{Transport: transport},
	})
	reference := Reference{Backend: BackendDirect, Provider: provider, Model: "m"}
	client, err := factory.Client(context.Background(), reference)
	if err != nil {
		return nil, err
	}
	_, err = complete(context.Background(), client, Request{
		Model: reference, SessionID: sessionID,
		Messages: []Message{{Role: RoleUser, Content: []Content{TextContent("hi")}}},
	})
	return transport.seen, err
}

func TestOpenCodeGoIsToldTheSessionOfEveryCall(t *testing.T) {
	seen, _ := callWith(t, ProviderOpenCodeGo, ProviderCredential{APIKey: "k"}, "session-1")
	if seen == nil || seen.Header.Get("x-opencode-session") != "session-1" || seen.Header.Get("User-Agent") != "pod-harness" {
		t.Fatalf("request = %+v", seen)
	}
	if seen, err := callWith(t, ProviderOpenCodeGo, ProviderCredential{APIKey: "k"}, ""); err == nil || seen != nil {
		t.Fatalf("a call without a session was sent: %v", err)
	}
	if seen, _ := callWith(t, ProviderOpenAI, ProviderCredential{APIKey: "k"}, "session-1"); seen.Header.Get("x-opencode-session") != "" {
		t.Fatal("the session was sent to another provider")
	}
}

func TestARefusedCallSaysWhy(t *testing.T) {
	for _, provider := range []string{ProviderOpenAI, ProviderAnthropic} {
		if _, err := callWith(t, provider, ProviderCredential{APIKey: "k"}, "s"); err == nil || !strings.Contains(err.Error(), "the exact reason") {
			t.Fatalf("%s error = %v", provider, err)
		}
	}
}

func TestAnthropicCompatibleCallsTheGivenEndpointWithOnlyItsOwnCredential(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "key-of-this-machine")
	seen, _ := callWith(t, ProviderAnthropicCompatible, ProviderCredential{BaseURL: "http://example.test/anthropic", Headers: map[string]string{"X-Team": "a"}}, "s")
	if seen == nil || seen.URL.String() != "http://example.test/anthropic/v1/messages" || seen.Header.Get("X-Team") != "a" {
		t.Fatalf("request = %+v", seen)
	}
	if seen.Header.Get("Authorization") != "" || seen.Header.Get("X-Api-Key") != "" {
		t.Fatal("a credential of the environment was sent")
	}
	seen, _ = callWith(t, ProviderAnthropicCompatible, ProviderCredential{APIKey: "own", BaseURL: "http://example.test"}, "s")
	if seen.Header.Get("Authorization") != "Bearer own" {
		t.Fatalf("authorization = %q", seen.Header.Get("Authorization"))
	}
}

func TestAKeyStoredForAnotherAddressIsNotSentToTheProvider(t *testing.T) {
	if seen, err := callWith(t, ProviderOpenAI, ProviderCredential{APIKey: "k", BaseURL: "https://proxy.example.test"}, "s"); err == nil || seen != nil {
		t.Fatalf("the call was sent: %v", err)
	}
}

func TestTheSidecarIsToldTheSessionAndSaysWhoAnswered(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Answered-By", "account of "+r.Header.Get("X-Conversation"))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	factory := NewFactory(FactoryConfig{Sidecar: &SidecarEndpoint{
		BaseURL: server.URL, SessionHeader: "X-Conversation",
		AccountOf: func(header http.Header) string { return header.Get("X-Answered-By") },
	}})
	reference := Reference{Backend: BackendSidecar, Provider: "openai", Model: "m"}
	client, err := factory.Client(context.Background(), reference)
	if err != nil {
		t.Fatal(err)
	}
	response, err := complete(context.Background(), client, Request{Model: reference, SessionID: "s", Messages: []Message{{Role: RoleUser, Content: []Content{TextContent("hi")}}}})
	if err != nil || response.Account != "account of s" {
		t.Fatalf("account = %q, %v", response.Account, err)
	}
}
