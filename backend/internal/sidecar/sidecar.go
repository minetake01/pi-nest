// Package sidecar runs CLIProxyAPI, through which models of a subscription are
// called. A person installs it when they want that.
package sidecar

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
	"github.com/minetake01/pod-harness/backend/internal/program"
)

var cliProxyAPI = program.Definition{
	Name: "CLIProxyAPI", Repository: "router-for-me/CLIProxyAPI",
	Binary: "CLIProxyAPI", Aliases: []string{"cli-proxy-api"},
	Asset: func(version, goos, goarch string) string {
		arch, known := map[string]string{"amd64": "amd64", "arm64": "aarch64"}[goarch]
		if !known {
			return ""
		}
		switch goos {
		case "windows":
			return fmt.Sprintf("CLIProxyAPI_%s_%s_%s.zip", version, goos, arch)
		case "linux", "darwin":
			return fmt.Sprintf("CLIProxyAPI_%s_%s_%s.tar.gz", version, goos, arch)
		}
		return ""
	},
}

// Sidecar is the installed program with its logins.
type Sidecar struct {
	*program.Program
	dir string
}

func Open(dir string, log func(string)) *Sidecar {
	return &Sidecar{Program: program.Open(cliProxyAPI, dir, log), dir: dir}
}

// Process is a version that runs. Its keys are made for it and known only here.
type Process struct {
	BaseURL       string
	APIKey        string
	ManagementKey string
	Version       string
	running       *program.Running
	quotas        quotaReadings
}

// Exited is closed once the program has ended, whoever ended it.
func (p *Process) Exited() <-chan struct{} { return p.running.Exited() }

func (p *Process) Stop() { p.running.Stop() }

// Start runs a version for this PC only. Its management API is never open to a
// GUI directly.
func (s *Sidecar) Start(ctx context.Context, version string) (*Process, error) {
	return s.start(ctx, version, s.dir, "sidecar.log")
}

// Update goes over to a release once it has shown that it starts. It is tried in
// a place of its own, without the logins: the version in use may be running.
func (s *Sidecar) Update(ctx context.Context, release program.Release, got func(int64)) error {
	if err := s.Get(ctx, release, got); err != nil {
		return err
	}
	return s.Use(release.Version, func() error {
		place, err := os.MkdirTemp("", "pod-harness-sidecar-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(place)
		process, err := s.start(ctx, release.Version, place, "update.log")
		if err == nil {
			process.Stop()
		}
		return err
	})
}

// start keeps the settings and the logins of the run in dir. What it writes stays
// with the sidecar, where a person finds it after a failure.
func (s *Sidecar) start(ctx context.Context, version, dir, log string) (*Process, error) {
	process := &Process{Version: version, APIKey: rand.Text(), ManagementKey: rand.Text()}
	logins := filepath.Join(dir, "auths")
	if err := os.MkdirAll(logins, 0o700); err != nil {
		return nil, err
	}
	running, err := s.Program.Start(ctx, version, program.Launch{
		Args: func(port int) ([]string, error) {
			path := filepath.Join(dir, "run", "config.yaml")
			return []string{"--config", path}, atomicfile.Write(path, []byte(process.config(port, logins)), atomicfile.Private)
		},
		Log: filepath.Join(s.dir, "logs", log), Ready: "/v1/models", Key: process.APIKey, Within: 30 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	process.running, process.BaseURL = running, running.URL
	return process, nil
}

func (p *Process) config(port int, logins string) string {
	// %q writes what YAML reads in double quotes.
	return fmt.Sprintf(`config-version: 8
server:
  host: "127.0.0.1"
  port: %d
auth-dir: %q
management:
  allow-remote: false
  secret-key: %q
  disable-control-panel: true
  disable-auto-update-panel: true
access:
  api-keys:
    - %q
routing:
  session-affinity: true
`, port, logins, p.ManagementKey, p.APIKey)
}
