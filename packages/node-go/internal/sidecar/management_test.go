package sidecar

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagementOAuthFlowUsesLoopbackAndManagementKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer management-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v8/management/oauth/auth-url" && r.Method == http.MethodPost:
			if r.URL.Query().Get("provider") != "codex" {
				http.Error(w, "provider", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"url":"https://auth.example.test/authorize?state=state-1&code_challenge=x","state":"state-1"}`))
		case r.URL.Path == "/v8/management/oauth/status":
			if r.URL.Query().Get("state") != "state-1" {
				http.Error(w, "state", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","completed":false}`))
		case r.URL.Path == "/v8/management/oauth/callback" && r.Method == http.MethodPost:
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !strings.Contains(body["redirect_url"], "code=abc") {
				http.Error(w, "redirect", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","completed":true}`))
		case r.URL.Path == "/v8/management/oauth/session" && r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"status":"ok","cancelled":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	management := &Management{
		Process: &Process{BaseURL: server.URL, ManagementKey: "management-key"},
		Client:  server.Client(),
	}
	start, err := management.StartOAuth(context.Background(), "codex")
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}
	if start.State != "state-1" || !strings.Contains(start.URL, "auth.example.test") {
		t.Fatalf("start = %+v", start)
	}
	status, err := management.OAuthStatus(context.Background(), start.State)
	if err != nil {
		t.Fatalf("OAuthStatus: %v", err)
	}
	if status["status"] != "ok" {
		t.Fatalf("status = %+v", status)
	}
	completed, err := management.CompleteOAuth(context.Background(), "http://127.0.0.1:1455/callback?code=abc&state=state-1")
	if err != nil {
		t.Fatalf("CompleteOAuth: %v", err)
	}
	if completed["completed"] != true {
		t.Fatalf("completed = %+v", completed)
	}
	if err := management.CancelOAuth(context.Background(), start.State); err != nil {
		t.Fatalf("CancelOAuth: %v", err)
	}
}

func TestManagementRejectsMissingSidecar(t *testing.T) {
	management := &Management{}
	if _, err := management.StartOAuth(context.Background(), "codex"); err == nil {
		t.Fatal("StartOAuth succeeded without a sidecar")
	}
}
