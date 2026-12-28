package sidecar

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestRealCLIProxyAPI downloads CLIProxyAPI into the folder that
// PI_NEST_CLIPROXYAPI_REAL names, unless it is there, and runs it. It is skipped
// otherwise.
func TestRealCLIProxyAPI(t *testing.T) {
	folder := os.Getenv("PI_NEST_CLIPROXYAPI_REAL")
	if folder == "" {
		t.Skip("set PI_NEST_CLIPROXYAPI_REAL to use the real sidecar")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	installed := Open(folder)
	release, err := installed.Check(ctx)
	if err == nil {
		err = installed.Get(ctx, release, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	var process *Process
	run := func() (err error) {
		process, err = installed.Start(ctx, release.Version)
		return err
	}
	if err := installed.Use(release.Version, run); err != nil {
		t.Fatal(err)
	}
	if process == nil && run() != nil {
		t.Fatal("it does not start again")
	}
	defer process.Stop()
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
	t.Logf("credentials: %d", len(credentials))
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
