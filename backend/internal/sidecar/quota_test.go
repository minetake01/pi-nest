package sidecar

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAccountOfReadsTheSelectedCredential(t *testing.T) {
	header := http.Header{}
	header.Set("X-CPA-TRACE-ID", "20261226203648-0123456789abcdef-019b5a3e-0000-7000-8000-000000000000")
	if got := AccountOf(header); got != "0123456789abcdef" {
		t.Errorf("account = %q", got)
	}
	header.Set("X-CPA-TRACE-ID", "something else")
	if got := AccountOf(header); got != "" {
		t.Errorf("account = %q", got)
	}
}

func TestQuotasCoverTheAccountsThatServeTheModel(t *testing.T) {
	usage := map[string]string{
		"a1": `{"five_hour":{"utilization":25,"resets_at":"2026-12-26T12:00:00Z"},"seven_day":{"utilization":60.5,"resets_at":null},
			"seven_day_opus":null,"limits":[{"kind":"weekly_scoped","percent":80,"scope":{"model":{"display_name":"Opus"}}}]}`,
		"a2": `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_at":1798286400},"secondary_window":null},
			"additional_rate_limits":[{"limit_name":"Spark","rate_limit":{"primary_window":{"used_percent":5,"limit_window_seconds":604800}}}]}`,
	}
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[
				{"name":"c.json","provider":"claude","email":"c@x","auth_index":"a1"},
				{"name":"o.json","provider":"codex","email":"o@x","auth_index":"a2","id_token":{"chatgpt_account_id":"acct"}},
				{"name":"k.json","provider":"kimi","email":"k@x","auth_index":"a3"},
				{"name":"e.json","provider":"claude","email":"e@x","auth_index":"a4"},
				{"name":"off.json","provider":"claude","auth_index":"a5","disabled":true},
				{"name":"other.json","provider":"claude","auth_index":"a6"}]}`))
		case "/v8/management/credentials/models":
			if r.URL.Query().Get("name") == "other.json" {
				_, _ = w.Write([]byte(`{"models":[{"id":"another"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"models":[{"id":"m"}]}`))
		case "/v8/management/requests/api-call":
			asked++
			var call struct {
				AuthIndex string            `json:"auth_index"`
				Header    map[string]string `json:"header"`
			}
			_ = json.NewDecoder(r.Body).Decode(&call)
			if call.AuthIndex == "a2" && call.Header["Chatgpt-Account-Id"] != "acct" {
				t.Errorf("codex header = %v", call.Header)
			}
			answer := map[string]any{"status_code": 200, "body": usage[call.AuthIndex]}
			if usage[call.AuthIndex] == "" {
				answer = map[string]any{"status_code": 401, "body": "secret upstream text"}
			}
			_ = json.NewEncoder(w).Encode(answer)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	management := &Management{Process: &Process{BaseURL: server.URL}, Client: server.Client()}
	quotas, err := management.Quotas(context.Background(), "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(quotas) != 4 {
		t.Fatalf("quotas = %+v", quotas)
	}
	claude, codex, kimi, expired := quotas[0], quotas[1], quotas[2], quotas[3]
	if claude.Account != "a1" || claude.Name != "c@x" || len(claude.Windows) != 3 ||
		claude.Windows[0].Seconds != 18000 || claude.Windows[0].UsedPercent != 25 || claude.Windows[0].ResetsAt == nil ||
		claude.Windows[1].Seconds != 604800 || claude.Windows[1].ResetsAt != nil || claude.Windows[2].Scope != "Opus" {
		t.Errorf("claude = %+v", claude)
	}
	if len(codex.Windows) != 2 || codex.Windows[0].UsedPercent != 10 || codex.Windows[0].Scope != "" ||
		*codex.Windows[0].ResetsAt != "2026-12-26T12:00:00Z" || codex.Windows[1].Scope != "Spark" {
		t.Errorf("codex = %+v", codex)
	}
	if kimi.Problem == "" || len(kimi.Windows) != 0 {
		t.Errorf("kimi = %+v", kimi)
	}
	if !strings.Contains(expired.Problem, "401") || strings.Contains(expired.Problem, "secret") {
		t.Errorf("expired = %+v", expired)
	}
	if _, err := management.Quotas(context.Background(), "m"); err != nil || asked != 3 {
		t.Errorf("asked %d times for three accounts, %v", asked, err)
	}
}
