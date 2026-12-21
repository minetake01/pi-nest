package sidecar

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func fakeReleaseServer(t *testing.T, latestVersion string, archive []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test/repo/releases/latest":
			_, _ = fmt.Fprintf(w, `{"tag_name":"v%s","assets":[`+
				`{"name":"CLIProxyAPI_%s_windows_amd64.zip","browser_download_url":"http://%s/asset"},`+
				`{"name":"checksums.txt","browser_download_url":"http://%s/checksums"}]}`,
				latestVersion, latestVersion, r.Host, r.Host)
		case "/asset":
			_, _ = w.Write(archive)
		case "/checksums":
			_, _ = fmt.Fprintf(w, "%s  CLIProxyAPI_%s_windows_amd64.zip\n", sha256Hex(archive), latestVersion)
		default:
			http.NotFound(w, r)
		}
	}))
}

func newUpdateManager(t *testing.T, server *httptest.Server) *Manager {
	t.Helper()
	manager := &Manager{
		Root:    t.TempDir(),
		Repo:    "test/repo",
		GOOS:    "windows",
		GOARCH:  "amd64",
		Client:  server.Client(),
		APIBase: server.URL,
	}
	if err := os.MkdirAll(filepath.Dir(manager.InstalledBinary("8.0.0")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.InstalledBinary("8.0.0"), []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveVersion("8.0.0"); err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestUpdateStartsNewVersionAndKeepsPrevious(t *testing.T) {
	server := fakeReleaseServer(t, "9.0.0", buildZip(t, "CLIProxyAPI.exe"))
	defer server.Close()
	manager := newUpdateManager(t, server)
	var started []string
	manager.startProcess = func(_ context.Context, version string) (*Process, error) {
		started = append(started, version)
		return &Process{Version: version}, nil
	}
	manager.stopProcess = func(*Process) error { return nil }

	next, version, err := manager.Update(context.Background(), "8.0.0", &Process{Version: "8.0.0"})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if version != "9.0.0" || next == nil || next.Version != "9.0.0" {
		t.Fatalf("version=%q next=%v", version, next)
	}
	if len(started) != 1 || started[0] != "9.0.0" {
		t.Fatalf("started = %v", started)
	}
	if !manager.Installed("8.0.0") || !manager.Installed("9.0.0") {
		t.Fatal("versions were not both kept")
	}
	state, _ := manager.CurrentState()
	if state.Version != "9.0.0" {
		t.Fatalf("state = %+v", state)
	}
}

func TestUpdateRollsBackWhenNewVersionFailsToStart(t *testing.T) {
	server := fakeReleaseServer(t, "9.0.0", buildZip(t, "CLIProxyAPI.exe"))
	defer server.Close()
	manager := newUpdateManager(t, server)
	var started []string
	manager.startProcess = func(_ context.Context, version string) (*Process, error) {
		started = append(started, version)
		if version == "9.0.0" {
			return nil, errors.New("new version exited")
		}
		return &Process{Version: version}, nil
	}
	manager.stopProcess = func(*Process) error { return nil }

	next, version, err := manager.Update(context.Background(), "8.0.0", &Process{Version: "8.0.0"})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("err = %v", err)
	}
	if next == nil || next.Version != "8.0.0" || version != "8.0.0" {
		t.Fatalf("next=%v version=%q", next, version)
	}
	if len(started) != 2 || started[0] != "9.0.0" || started[1] != "8.0.0" {
		t.Fatalf("started = %v", started)
	}
	state, _ := manager.CurrentState()
	if state.Version != "8.0.0" {
		t.Fatalf("state after rollback = %+v", state)
	}
}

func TestUpdateDoesNothingWhenAlreadyLatest(t *testing.T) {
	server := fakeReleaseServer(t, "8.0.0", buildZip(t, "CLIProxyAPI.exe"))
	defer server.Close()
	manager := newUpdateManager(t, server)
	manager.startProcess = func(_ context.Context, version string) (*Process, error) {
		t.Fatalf("started %s unexpectedly", version)
		return nil, nil
	}
	current := &Process{Version: "8.0.0"}
	next, version, err := manager.Update(context.Background(), "8.0.0", current)
	if err != nil || next != current || version != "8.0.0" {
		t.Fatalf("Update = %v %q %v", next, version, err)
	}
}
