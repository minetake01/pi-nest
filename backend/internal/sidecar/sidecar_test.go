package sidecar

import (
	"strings"
	"testing"
)

func TestTheConfigurationIsForThisPCOnly(t *testing.T) {
	process := &Process{APIKey: "api", ManagementKey: "mgmt"}
	config := process.config(12345, `C:\logins`)
	for _, want := range []string{`host: "127.0.0.1"`, "port: 12345", "allow-remote: false", `secret-key: "mgmt"`, `- "api"`, `auth-dir: "C:\\logins"`, "session-affinity: true"} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
}

func TestTheReleaseNamesItsFilesAfterTheSystem(t *testing.T) {
	for system, want := range map[[2]string]string{
		{"linux", "arm64"}:   "CLIProxyAPI_8.1.33_linux_aarch64.tar.gz",
		{"windows", "amd64"}: "CLIProxyAPI_8.1.33_windows_amd64.zip",
		{"linux", "riscv64"}: "",
	} {
		if got := cliProxyAPI.Asset("8.1.33", system[0], system[1]); got != want {
			t.Errorf("%v = %q", system, got)
		}
	}
}
