package config

import (
	"testing"
	"time"
)

func TestLoadFromUsesExistingNodeEnvironmentContract(t *testing.T) {
	env := map[string]string{
		"PI_NEST_HUB_URL":            "https://hub.example.test/base/",
		"PI_NEST_HUB_TOKEN":          "token",
		"PI_NEST_NODE_ID":            "node-1",
		"PI_NEST_NODE_STATE_DIR":     "state",
		"PI_NEST_NODE_APPROVAL_MODE": "supervised",
	}
	cfg, err := LoadFrom(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.HubURL != "https://hub.example.test/base" {
		t.Fatalf("HubURL = %q", cfg.HubURL)
	}
	if cfg.ApprovalMode != ApprovalSupervised {
		t.Fatalf("ApprovalMode = %q", cfg.ApprovalMode)
	}
	if cfg.StateDir != "state" {
		t.Fatalf("StateDir = %q", cfg.StateDir)
	}
}

func TestLoadFromDefaults(t *testing.T) {
	env := map[string]string{
		"PI_NEST_HUB_TOKEN": "token",
		"PI_NEST_NODE_ID":   "node-1",
	}
	cfg, err := LoadFrom(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.HubURL != "http://127.0.0.1:8080" {
		t.Fatalf("HubURL = %q", cfg.HubURL)
	}
	if cfg.ApprovalMode != ApprovalAutoSafe {
		t.Fatalf("ApprovalMode = %q", cfg.ApprovalMode)
	}
	if cfg.StateDir == "" {
		t.Fatal("StateDir is empty")
	}
}

func TestLoadFromRejectsMissingRequiredValues(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "token", env: map[string]string{"PI_NEST_NODE_ID": "node-1"}},
		{name: "node id", env: map[string]string{"PI_NEST_HUB_TOKEN": "token"}},
		{name: "approval mode", env: map[string]string{
			"PI_NEST_HUB_TOKEN":          "token",
			"PI_NEST_NODE_ID":            "node-1",
			"PI_NEST_NODE_APPROVAL_MODE": "sometimes",
		}},
		{name: "hub scheme", env: map[string]string{
			"PI_NEST_HUB_URL":   "ftp://hub.example.test",
			"PI_NEST_HUB_TOKEN": "token",
			"PI_NEST_NODE_ID":   "node-1",
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := LoadFrom(func(key string) string { return test.env[key] }); err == nil {
				t.Fatal("LoadFrom succeeded")
			}
		})
	}
}

func TestDeriveWebSocketURL(t *testing.T) {
	tests := []struct {
		hub  string
		want string
	}{
		{hub: "http://127.0.0.1:8080", want: "ws://127.0.0.1:8080/ws"},
		{hub: "https://hub.example.test/base/", want: "wss://hub.example.test/base/ws"},
	}
	for _, test := range tests {
		got, err := DeriveWebSocketURL(test.hub)
		if err != nil {
			t.Fatalf("DeriveWebSocketURL(%q): %v", test.hub, err)
		}
		if got != test.want {
			t.Fatalf("DeriveWebSocketURL(%q) = %q, want %q", test.hub, got, test.want)
		}
	}
}

func TestSessionMonitorConfiguration(t *testing.T) {
	base := map[string]string{"PI_NEST_HUB_TOKEN": "token", "PI_NEST_NODE_ID": "node-1"}
	disabled, err := LoadFrom(func(key string) string { return base[key] })
	if err != nil {
		t.Fatalf("disabled monitor: %v", err)
	}
	if disabled.SessionMonitorType != "" {
		t.Fatalf("monitor should be disabled by default: %+v", disabled)
	}
	enabled := map[string]string{
		"PI_NEST_HUB_TOKEN": "token", "PI_NEST_NODE_ID": "node-1",
		"PI_NEST_SESSION_MONITOR_TYPE":        "llm",
		"PI_NEST_SESSION_MONITOR_MODEL":       "direct:openai/gpt-test",
		"PI_NEST_SESSION_MONITOR_INTERVAL_MS": "5000",
	}
	cfg, err := LoadFrom(func(key string) string { return enabled[key] })
	if err != nil {
		t.Fatalf("enabled monitor: %v", err)
	}
	if cfg.SessionMonitorType != "llm" || cfg.SessionMonitorModel != "direct:openai/gpt-test" || cfg.SessionMonitorInterval != 5*time.Second {
		t.Fatalf("monitor config = %+v", cfg)
	}
	missingModel := map[string]string{
		"PI_NEST_HUB_TOKEN": "token", "PI_NEST_NODE_ID": "node-1",
		"PI_NEST_SESSION_MONITOR_TYPE": "llm",
	}
	if _, err := LoadFrom(func(key string) string { return missingModel[key] }); err == nil {
		t.Fatal("accepted an enabled monitor without a model")
	}
	badType := map[string]string{
		"PI_NEST_HUB_TOKEN": "token", "PI_NEST_NODE_ID": "node-1",
		"PI_NEST_SESSION_MONITOR_TYPE": "magic", "PI_NEST_SESSION_MONITOR_MODEL": "direct:openai/gpt-test",
	}
	if _, err := LoadFrom(func(key string) string { return badType[key] }); err == nil {
		t.Fatal("accepted an unknown monitor type")
	}
	legacy := map[string]string{
		"PI_NEST_HUB_TOKEN": "token", "PI_NEST_NODE_ID": "node-1",
		"PI_NEST_SESSION_MONITOR_TYPE": "llm",
		"PI_NEST_SESSION_MONITOR_MODEL": "monitor-model",
		"PI_NEST_SESSION_MONITOR_BASE_URL": "https://monitor.example.test/v1",
		"PI_NEST_SESSION_MONITOR_API_KEY": "secret",
	}
	legacyConfig, err := LoadFrom(func(key string) string { return legacy[key] })
	if err != nil {
		t.Fatalf("legacy monitor env: %v", err)
	}
	if legacyConfig.SessionMonitorModel != "direct:session-monitor/monitor-model" {
		t.Fatalf("legacy monitor model = %q", legacyConfig.SessionMonitorModel)
	}
	if legacyConfig.SessionMonitorBaseURL != "https://monitor.example.test/v1" || legacyConfig.SessionMonitorAPIKey != "secret" {
		t.Fatalf("legacy monitor credential = %+v", legacyConfig)
	}
}
