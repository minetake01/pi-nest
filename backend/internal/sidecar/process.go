package sidecar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type State struct {
	Version       string `json:"version"`
	APIKey        string `json:"api_key"`
	ManagementKey string `json:"management_key"`
}

type Process struct {
	cmd           *exec.Cmd
	exited        chan struct{}
	BaseURL       string
	Port          int
	APIKey        string
	ManagementKey string
	Version       string
	quotas        quotaReadings
}

type Model struct {
	ID      string `json:"id"`
	OwnedBy string `json:"owned_by"`
}

// ListModels asks the running sidecar which subscription models it exposes.
func (p *Process) ListModels(ctx context.Context) ([]Model, error) {
	var body struct {
		Data []Model `json:"data"`
	}
	err := p.listModels(ctx, "", &body)
	return body.Data, err
}

// ListDecisionModels returns those that answer decision questions. The sidecar
// says so only in the list it makes for the client pi, which lacks the owners.
func (p *Process) ListDecisionModels(ctx context.Context) ([]Model, error) {
	var body struct {
		Models []struct {
			Slug              string `json:"slug"`
			SupportsDecisions bool   `json:"supports_decisions"`
		} `json:"models"`
	}
	if err := p.listModels(ctx, "?client_version=pi", &body); err != nil {
		return nil, err
	}
	deciding := map[string]bool{}
	for _, item := range body.Models {
		if item.SupportsDecisions {
			deciding[item.Slug] = true
		}
	}
	if len(deciding) == 0 {
		return nil, nil
	}
	models, err := p.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(models, func(item Model) bool { return !deciding[item.ID] }), nil
}

func (p *Process) listModels(ctx context.Context, query string, body any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.BaseURL+"/v1/models"+query, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+p.APIKey)
	response, err := (&http.Client{Timeout: 15 * time.Second}).Do(request)
	if err != nil {
		return fmt.Errorf("list sidecar models: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("list sidecar models: HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(body); err != nil {
		return fmt.Errorf("parse sidecar models: %w", err)
	}
	return nil
}

// Exited is closed once the program has ended, whoever ended it.
func (p *Process) Exited() <-chan struct{} { return p.exited }

func (p *Process) Stop() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	// Wait for the process to be gone, not just for Kill to be requested.
	// Windows keeps its log and executable handles locked until then, and an
	// update must be able to replace the old version's files.
	_ = p.cmd.Process.Kill()
	select {
	case <-p.exited:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("sidecar process did not exit")
	}
}

func (m *Manager) StatePath() string {
	return filepath.Join(m.Root, "state.json")
}

// CurrentState returns the persisted sidecar state without creating keys. A
// missing state means the sidecar has never been installed.
func (m *Manager) CurrentState() (State, error) {
	raw, err := os.ReadFile(m.StatePath())
	if os.IsNotExist(err) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(raw, &state); err != nil {
		return State{}, fmt.Errorf("parse sidecar state: %w", err)
	}
	return state, nil
}

func (m *Manager) SaveVersion(version string) error {
	state, err := m.loadOrCreateState()
	if err != nil {
		return err
	}
	state.Version = version
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return os.WriteFile(m.StatePath(), data, 0o600)
}

func (m *Manager) loadOrCreateState() (State, error) {
	raw, err := os.ReadFile(m.StatePath())
	if err == nil {
		var state State
		if err := json.Unmarshal(raw, &state); err != nil {
			return State{}, fmt.Errorf("parse sidecar state: %w", err)
		}
		if state.APIKey != "" && state.ManagementKey != "" {
			return state, nil
		}
	} else if !os.IsNotExist(err) {
		return State{}, err
	}
	state := State{}
	state.APIKey, err = randomKey()
	if err != nil {
		return State{}, err
	}
	state.ManagementKey, err = randomKey()
	if err != nil {
		return State{}, err
	}
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return State{}, err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return State{}, err
	}
	if err := os.WriteFile(m.StatePath(), data, 0o600); err != nil {
		return State{}, fmt.Errorf("write sidecar state: %w", err)
	}
	return state, nil
}

func randomKey() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate sidecar key: %w", err)
	}
	return hex.EncodeToString(value), nil
}

func freeLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find sidecar loopback port: %w", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// Start launches one installed version on a random loopback port with keys
// generated by the node. The management API is restricted to localhost and is
// never exposed to the GUI directly.
func (m *Manager) Start(ctx context.Context, version string) (*Process, error) {
	binary := m.InstalledBinary(version)
	if !m.Installed(version) {
		return nil, fmt.Errorf("CLIProxyAPI %s is not installed", version)
	}
	state, err := m.loadOrCreateState()
	if err != nil {
		return nil, err
	}
	port, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	runDir := filepath.Join(m.Root, "run")
	authDir := filepath.Join(m.Root, "auths")
	logDir := filepath.Join(m.Root, "logs")
	for _, dir := range []string{runDir, authDir, logDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	configPath := filepath.Join(runDir, "config.yaml")
	if err := os.WriteFile(configPath, []byte(sidecarConfig(port, authDir, state)), 0o600); err != nil {
		return nil, fmt.Errorf("write sidecar config: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(logDir, "sidecar.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	command := exec.Command(binary, "--config", configPath)
	command.Stdout = logFile
	command.Stderr = logFile
	if err := command.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start CLIProxyAPI: %w", err)
	}
	// The child has its own copy of the handle; the parent must let go or the
	// log stays locked (and a failed update can never remove this version).
	_ = logFile.Close()
	process := &Process{
		cmd:           command,
		exited:        make(chan struct{}),
		BaseURL:       fmt.Sprintf("http://127.0.0.1:%d", port),
		Port:          port,
		APIKey:        state.APIKey,
		ManagementKey: state.ManagementKey,
		Version:       version,
	}
	go func() {
		_ = command.Wait()
		close(process.exited)
	}()
	if err := waitHealthy(ctx, process); err != nil {
		_ = process.Stop()
		return nil, err
	}
	return process, nil
}

func sidecarConfig(port int, authDir string, state State) string {
	escaped := func(value string) string {
		return strings.ReplaceAll(value, `\`, `\\`)
	}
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
`, port, escaped(authDir), state.ManagementKey, state.APIKey)
}

func waitHealthy(ctx context.Context, process *Process) error {
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, process.BaseURL+"/v1/models", nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+process.APIKey)
		response, err := client.Do(request)
		if err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("CLIProxyAPI %s did not become healthy on loopback port %d", process.Version, process.Port)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-process.exited:
			return fmt.Errorf("CLIProxyAPI %s exited while starting; see its log", process.Version)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// CheckForUpdate compares the newest published version with the installed one.
func (m *Manager) CheckForUpdate(ctx context.Context, currentVersion string) (Release, bool, error) {
	release, err := m.Latest(ctx)
	if err != nil {
		return Release{}, false, err
	}
	return release, release.Version != currentVersion, nil
}
