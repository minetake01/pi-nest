package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// SessionHeader tells CLIProxyAPI which conversation a call belongs to, so that
// it keeps the conversation on one account.
const SessionHeader = "X-Session-ID"

// The header is "<time>-<auth index>-<request id>".
var tracePattern = regexp.MustCompile(`^\d{14}-([0-9a-f]{16})-`)

// AccountOf reads which stored login answered a call; empty when the response
// does not say.
func AccountOf(header http.Header) string {
	match := tracePattern.FindStringSubmatch(header.Get("X-CPA-TRACE-ID"))
	if match == nil {
		return ""
	}
	return match[1]
}

// AccountQuota is how much of its plan one login has used.
type AccountQuota struct {
	Account  string        `json:"account"`
	Name     string        `json:"name"`
	Provider string        `json:"provider"`
	Windows  []QuotaWindow `json:"windows"`
	// Problem says why there are no windows.
	Problem string `json:"problem,omitempty"`
}

// QuotaWindow is one limit of a plan. Scope names the only model it is for, and
// Seconds is 0 when the provider does not say how long the window is.
type QuotaWindow struct {
	Seconds     int64   `json:"seconds"`
	Scope       string  `json:"scope"`
	UsedPercent float64 `json:"used_percent"`
	ResetsAt    *string `json:"resets_at"`
}

// The providers limit how often an account may ask for its usage, and refuse
// for minutes once it asked too often.
const (
	quotaAge   = 3 * time.Minute
	problemAge = time.Minute
)

// quotaReadings holds the last answer about each login, whoever asked for it.
type quotaReadings struct {
	mu   sync.Mutex
	last map[string]quotaReading
}

type quotaReading struct {
	at      time.Time
	windows []QuotaWindow
	err     error
}

func (r *quotaReadings) read(account string, ask func() ([]QuotaWindow, error)) ([]QuotaWindow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	last, ok := r.last[account]
	age := quotaAge
	if last.err != nil {
		age = problemAge
	}
	if !ok || time.Since(last.at) >= age {
		windows, err := ask()
		last = quotaReading{time.Now(), windows, err}
		if r.last == nil {
			r.last = map[string]quotaReading{}
		}
		r.last[account] = last
	}
	return last.windows, last.err
}

type login struct {
	Credential
	AuthIndex string `json:"auth_index"`
	IDToken   struct {
		AccountID string `json:"chatgpt_account_id"`
	} `json:"id_token"`
}

// Quotas reads the plan usage of every enabled login that serves the model. One
// that cannot be read says so and leaves the others readable.
func (m *Management) Quotas(ctx context.Context, model string) ([]AccountQuota, error) {
	var logins []login
	if err := m.list(ctx, "/credentials", "files", &logins); err != nil {
		return nil, err
	}
	logins = slices.DeleteFunc(logins, func(item login) bool { return item.Disabled || item.AuthIndex == "" })
	quotas := []AccountQuota{}
	for _, item := range logins {
		serves, err := m.serves(ctx, item.Name, model)
		if err != nil {
			return nil, err
		}
		if !serves {
			continue
		}
		quota := AccountQuota{Account: item.AuthIndex, Name: item.Email, Provider: item.Provider, Windows: []QuotaWindow{}}
		if quota.Name == "" {
			quota.Name = item.Name
		}
		windows, err := m.Process.quotas.read(item.AuthIndex, func() ([]QuotaWindow, error) { return m.windows(ctx, item) })
		if err != nil {
			quota.Problem = err.Error()
		} else {
			quota.Windows = windows
		}
		quotas = append(quotas, quota)
	}
	return quotas, nil
}
func (m *Management) serves(ctx context.Context, name, model string) (bool, error) {
	var models []Model
	if err := m.list(ctx, "/credentials/models?name="+url.QueryEscape(name), "models", &models); err != nil {
		return false, err
	}
	return slices.ContainsFunc(models, func(item Model) bool { return item.ID == model }), nil
}

func (m *Management) windows(ctx context.Context, item login) ([]QuotaWindow, error) {
	switch item.Provider {
	case "claude":
		var usage claudeUsage
		err := m.ask(ctx, item.AuthIndex, "https://api.anthropic.com/api/oauth/usage", map[string]string{"anthropic-beta": "oauth-2025-04-20"}, &usage)
		return usage.windows(), err
	case "codex":
		headers := map[string]string{}
		if item.IDToken.AccountID != "" {
			headers["Chatgpt-Account-Id"] = item.IDToken.AccountID
		}
		var usage codexUsage
		err := m.ask(ctx, item.AuthIndex, "https://chatgpt.com/backend-api/wham/usage", headers, &usage)
		return usage.windows(), err
	default:
		return nil, fmt.Errorf("このサービスの残量の取得には対応していません")
	}
}

// ask reads a provider's own address with a stored login. The sidecar puts the
// token in, so it never comes here.
func (m *Management) ask(ctx context.Context, authIndex, address string, headers map[string]string, target any) error {
	headers["Authorization"] = "Bearer $TOKEN$"
	headers["Accept"] = "application/json"
	headers["User-Agent"] = "pod-harness"
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	result, err := m.call(ctx, http.MethodPost, "/requests/api-call", map[string]any{
		"auth_index": authIndex, "method": http.MethodGet, "url": address, "header": headers,
	})
	if err != nil {
		return err
	}
	if status, _ := result["status_code"].(float64); status != http.StatusOK {
		return fmt.Errorf("サービスが HTTP %.0f を返しました", status)
	}
	body, _ := result["body"].(string)
	if err := json.Unmarshal([]byte(body), target); err != nil {
		return fmt.Errorf("サービスの応答を読み取れません: %w", err)
	}
	return nil
}

const (
	fiveHours = 5 * 60 * 60
	oneWeek   = 7 * 24 * 60 * 60
)

type claudeWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *string  `json:"resets_at"`
}

type claudeUsage struct {
	FiveHour       *claudeWindow `json:"five_hour"`
	SevenDay       *claudeWindow `json:"seven_day"`
	SevenDayOpus   *claudeWindow `json:"seven_day_opus"`
	SevenDaySonnet *claudeWindow `json:"seven_day_sonnet"`
	Limits         []struct {
		Kind     string   `json:"kind"`
		Percent  *float64 `json:"percent"`
		ResetsAt *string  `json:"resets_at"`
		Scope    *struct {
			Model *struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	} `json:"limits"`
}

func (u claudeUsage) windows() []QuotaWindow {
	windows := []QuotaWindow{}
	add := func(seconds int64, scope string, used *float64, resetsAt *string) {
		known := slices.ContainsFunc(windows, func(window QuotaWindow) bool {
			return window.Seconds == seconds && strings.EqualFold(window.Scope, scope)
		})
		if used != nil && !known {
			windows = append(windows, QuotaWindow{Seconds: seconds, Scope: scope, UsedPercent: *used, ResetsAt: resetsAt})
		}
	}
	named := func(seconds int64, scope string, window *claudeWindow) {
		if window != nil {
			add(seconds, scope, window.Utilization, window.ResetsAt)
		}
	}
	named(fiveHours, "", u.FiveHour)
	named(oneWeek, "", u.SevenDay)
	for _, limit := range u.Limits {
		if limit.Kind == "weekly_scoped" && limit.Scope != nil && limit.Scope.Model != nil {
			add(oneWeek, limit.Scope.Model.DisplayName, limit.Percent, limit.ResetsAt)
		}
	}
	named(oneWeek, "Opus", u.SevenDayOpus)
	named(oneWeek, "Sonnet", u.SevenDaySonnet)
	return windows
}

type codexLimit struct {
	Primary   *codexWindow `json:"primary_window"`
	Secondary *codexWindow `json:"secondary_window"`
}

type codexWindow struct {
	UsedPercent *float64 `json:"used_percent"`
	Seconds     int64    `json:"limit_window_seconds"`
	ResetAt     int64    `json:"reset_at"`
}

type codexUsage struct {
	RateLimit  *codexLimit `json:"rate_limit"`
	Additional []struct {
		Name      string      `json:"limit_name"`
		RateLimit *codexLimit `json:"rate_limit"`
	} `json:"additional_rate_limits"`
}

func (u codexUsage) windows() []QuotaWindow {
	windows := []QuotaWindow{}
	add := func(scope string, limit *codexLimit) {
		if limit == nil {
			return
		}
		for _, window := range []*codexWindow{limit.Primary, limit.Secondary} {
			if window == nil || window.UsedPercent == nil {
				continue
			}
			var resetsAt *string
			if window.ResetAt > 0 {
				at := time.Unix(window.ResetAt, 0).UTC().Format(time.RFC3339)
				resetsAt = &at
			}
			windows = append(windows, QuotaWindow{Seconds: window.Seconds, Scope: scope, UsedPercent: *window.UsedPercent, ResetsAt: resetsAt})
		}
	}
	add("", u.RateLimit)
	for _, extra := range u.Additional {
		add(extra.Name, extra.RateLimit)
	}
	return windows
}
