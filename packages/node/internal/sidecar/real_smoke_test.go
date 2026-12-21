package sidecar

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRealCLIProxyAPIStarts exercises the real sidecar binary when
// PI_NEST_CLIPROXYAPI_REAL points at a locally built CLIProxyAPI executable.
// It is skipped otherwise because the binary is a large external download.
func TestRealCLIProxyAPIStarts(t *testing.T) {
	source := os.Getenv("PI_NEST_CLIPROXYAPI_REAL")
	if source == "" {
		t.Skip("set PI_NEST_CLIPROXYAPI_REAL to run the real sidecar")
	}
	const version = "8.1.33"
	manager := NewManager(t.TempDir())
	target := manager.InstalledBinary(version)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := manager.SaveVersion(version); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	process, err := manager.Start(ctx, version)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		_ = process.Stop()
		// Give Windows a moment to release the inherited log handle after the
		// process exits before the temporary directory is removed.
		time.Sleep(500 * time.Millisecond)
	}()
	models, err := process.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	t.Logf("sidecar %s on %s exposes %d models", process.Version, process.BaseURL, len(models))
	management := &Management{Process: process}
	credentials, err := management.Credentials(ctx)
	if err != nil {
		t.Fatalf("management credentials: %v", err)
	}
	t.Logf("credentials: %.200s", string(credentials))
	start, err := management.StartOAuth(ctx, "codex")
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}
	if start.URL == "" || start.State == "" {
		t.Fatalf("OAuth start = %+v", start)
	}
	t.Logf("oauth url: %.120s state=%s", start.URL, start.State)
	status, err := management.OAuthStatus(ctx, start.State)
	if err != nil {
		t.Fatalf("OAuthStatus: %v", err)
	}
	t.Logf("oauth status: %v", status["status"])
	if err := management.CancelOAuth(ctx, start.State); err != nil {
		t.Fatalf("CancelOAuth: %v", err)
	}
}
