package config

import (
	"os"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/approval"
)

func TestLoadFromReadsTheEnvironment(t *testing.T) {
	env := map[string]string{

		"POD_HARNESS_NODE_ID":            "node-1",
		"POD_HARNESS_NODE_STATE_DIR":     "state",
		"POD_HARNESS_NODE_APPROVAL_MODE": "supervised",
	}
	cfg, err := LoadFrom(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.ApprovalMode != approval.ModeSupervised {
		t.Fatalf("ApprovalMode = %q", cfg.ApprovalMode)
	}
	if cfg.StateDir != "state" {
		t.Fatalf("StateDir = %q", cfg.StateDir)
	}
}

func TestLoadFromDefaults(t *testing.T) {
	env := map[string]string{}
	cfg, err := LoadFrom(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.ApprovalMode != approval.ModeAutoSafe {
		t.Fatalf("ApprovalMode = %q", cfg.ApprovalMode)
	}
	if cfg.StateDir == "" {
		t.Fatal("StateDir is empty")
	}
	if hostname, err := os.Hostname(); err != nil || cfg.NodeID != hostname {
		t.Fatalf("NodeID = %q, want the computer name %q (%v)", cfg.NodeID, hostname, err)
	}
}

func TestLoadFromRejectsAnUnknownApprovalMode(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "approval mode", env: map[string]string{

			"POD_HARNESS_NODE_ID":            "node-1",
			"POD_HARNESS_NODE_APPROVAL_MODE": "sometimes",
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

func TestSessionMonitorConfiguration(t *testing.T) {
	base := map[string]string{"POD_HARNESS_NODE_ID": "node-1"}
	disabled, err := LoadFrom(func(key string) string { return base[key] })
	if err != nil {
		t.Fatalf("disabled monitor: %v", err)
	}
	if disabled.SessionMonitorType != "" {
		t.Fatalf("monitor should be disabled by default: %+v", disabled)
	}
	enabled := map[string]string{
		"POD_HARNESS_SESSION_MONITOR_TYPE":        "llm",
		"POD_HARNESS_SESSION_MONITOR_MODEL":       "direct:openai/gpt-test",
		"POD_HARNESS_SESSION_MONITOR_INTERVAL_MS": "5000",
	}
	cfg, err := LoadFrom(func(key string) string { return enabled[key] })
	if err != nil {
		t.Fatalf("enabled monitor: %v", err)
	}
	if cfg.SessionMonitorType != "llm" || cfg.SessionMonitorModel != "direct:openai/gpt-test" || cfg.SessionMonitorInterval != 5*time.Second {
		t.Fatalf("monitor config = %+v", cfg)
	}
	missingModel := map[string]string{
		"POD_HARNESS_SESSION_MONITOR_TYPE": "llm",
	}
	if _, err := LoadFrom(func(key string) string { return missingModel[key] }); err == nil {
		t.Fatal("accepted an enabled monitor without a model")
	}
	badType := map[string]string{
		"POD_HARNESS_SESSION_MONITOR_TYPE": "magic", "POD_HARNESS_SESSION_MONITOR_MODEL": "direct:openai/gpt-test",
	}
	if _, err := LoadFrom(func(key string) string { return badType[key] }); err == nil {
		t.Fatal("accepted an unknown monitor type")
	}
}
