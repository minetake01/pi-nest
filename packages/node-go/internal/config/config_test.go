package config

import "testing"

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
