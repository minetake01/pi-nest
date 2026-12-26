package sidecar

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

func buildZip(t *testing.T, name string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	file, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("binary")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestInstallVerifiesChecksumAndExtracts(t *testing.T) {
	archive := buildZip(t, "CLIProxyAPI.exe")
	sum := sha256.Sum256(archive)
	var baseURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asset":
			_, _ = w.Write(archive)
		case "/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  CLIProxyAPI_8.1.33_windows_amd64.zip\n", hex.EncodeToString(sum[:]))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	baseURL = server.URL
	manager := &Manager{Root: t.TempDir(), GOOS: "windows", GOARCH: "amd64", Client: server.Client()}
	release := Release{Version: "8.1.33", Assets: map[string]string{
		"CLIProxyAPI_8.1.33_windows_amd64.zip": baseURL + "/asset",
		"checksums.txt":                        baseURL + "/checksums.txt",
	}}
	if err := manager.Install(context.Background(), release); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !manager.Installed("8.1.33") {
		t.Fatal("binary was not installed")
	}
	data, err := os.ReadFile(manager.InstalledBinary("8.1.33"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "binary" {
		t.Fatalf("binary = %q", data)
	}
}

func TestInstallRejectsBadChecksum(t *testing.T) {
	archive := buildZip(t, "CLIProxyAPI.exe")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/asset" {
			_, _ = w.Write(archive)
			return
		}
		_, _ = fmt.Fprintf(w, "%s  CLIProxyAPI_8.1.33_windows_amd64.zip\n", strings.Repeat("0", 64))
	}))
	defer server.Close()
	manager := &Manager{Root: t.TempDir(), GOOS: "windows", GOARCH: "amd64", Client: server.Client()}
	release := Release{Version: "8.1.33", Assets: map[string]string{
		"CLIProxyAPI_8.1.33_windows_amd64.zip": server.URL + "/asset",
		"checksums.txt":                        server.URL + "/checksums.txt",
	}}
	err := manager.Install(context.Background(), release)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("Install error = %v", err)
	}
	if manager.Installed("8.1.33") {
		t.Fatal("binary installed despite bad checksum")
	}
}

// Release 8.1.34 ships cli-proxy-api.exe; installs must still land on the
// canonical path every other version uses.
func TestInstallAcceptsUpstreamRenamedBinary(t *testing.T) {
	archive := buildZip(t, "cli-proxy-api.exe")
	sum := sha256.Sum256(archive)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asset":
			_, _ = w.Write(archive)
		case "/checksums.txt":
			_, _ = fmt.Fprintf(w, "%s  CLIProxyAPI_8.1.34_windows_amd64.zip\n", hex.EncodeToString(sum[:]))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	manager := &Manager{Root: t.TempDir(), GOOS: "windows", GOARCH: "amd64", Client: server.Client()}
	release := Release{Version: "8.1.34", Assets: map[string]string{
		"CLIProxyAPI_8.1.34_windows_amd64.zip": server.URL + "/asset",
		"checksums.txt":                        server.URL + "/checksums.txt",
	}}
	if err := manager.Install(context.Background(), release); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !manager.Installed("8.1.34") {
		t.Fatal("renamed binary was not installed at the canonical path")
	}
	data, err := os.ReadFile(manager.InstalledBinary("8.1.34"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "binary" {
		t.Fatalf("binary = %q", data)
	}
}

func TestAssetNameUsesReleaseNaming(t *testing.T) {
	manager := &Manager{GOOS: "linux", GOARCH: "arm64"}
	if got := manager.assetName("8.1.33"); got != "CLIProxyAPI_8.1.33_linux_aarch64.tar.gz" {
		t.Fatalf("asset name = %q", got)
	}
}

func TestStateGeneratesKeysOnce(t *testing.T) {
	manager := &Manager{Root: t.TempDir()}
	first, err := manager.loadOrCreateState()
	if err != nil {
		t.Fatal(err)
	}
	if first.APIKey == "" || first.ManagementKey == "" || first.APIKey == first.ManagementKey {
		t.Fatalf("state = %+v", first)
	}
	second, err := manager.loadOrCreateState()
	if err != nil {
		t.Fatal(err)
	}
	if second.APIKey != first.APIKey || second.ManagementKey != first.ManagementKey {
		t.Fatalf("state changed: %+v then %+v", first, second)
	}
	info, err := os.Stat(manager.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("state permissions = %v", info.Mode())
	}
}

func TestSidecarConfigUsesLoopbackAndSecrets(t *testing.T) {
	config := sidecarConfig(12345, `C:\auth`, State{APIKey: "api", ManagementKey: "mgmt"})
	for _, want := range []string{"host: \"127.0.0.1\"", "port: 12345", "allow-remote: false", `secret-key: "mgmt"`, `- "api"`, "session-affinity: true"} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
}
