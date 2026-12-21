package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDecisionClientUsesProviderEndpointAndBearer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/decisions" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "judge" {
			http.Error(w, "model", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":[{"name":"supplement","type":"choice","choice":"none"}]}`))
	}))
	defer server.Close()

	factory := NewFactory(FactoryConfig{Settings: &Settings{Providers: map[string]ProviderCredential{
		ProviderOpenAICompatible: {APIKey: "sk-test", BaseURL: server.URL + "/v1"},
	}}})
	reference := Reference{Backend: BackendDirect, Provider: ProviderOpenAICompatible, Model: "judge"}
	client, err := factory.DecisionClient(context.Background(), reference)
	if err != nil {
		t.Fatalf("DecisionClient: %v", err)
	}
	result, err := client.Decide(context.Background(), map[string]any{"model": "judge", "input": "x", "questions": []any{}})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	answers, ok := result["answers"].([]any)
	if !ok || len(answers) != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestDecisionClientRejectsUnsupportedProvider(t *testing.T) {
	factory := NewFactory(FactoryConfig{Settings: &Settings{}})
	_, err := factory.DecisionClient(context.Background(), Reference{Backend: BackendDirect, Provider: ProviderAnthropic, Model: "claude"})
	if err == nil {
		t.Fatal("Anthropic has no decisions interface")
	}
}
