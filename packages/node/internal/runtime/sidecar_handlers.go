package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/minetake01/pi-nest/node/internal/model"
	"github.com/minetake01/pi-nest/node/internal/sidecar"
)

func modelSidecarEndpoint(process *sidecar.Process) *model.SidecarEndpoint {
	return &model.SidecarEndpoint{BaseURL: process.BaseURL + "/v1", APIKey: process.APIKey}
}

func (r *Runtime) sidecarStatus(ctx context.Context) (map[string]any, error) {
	state, err := r.sidecar.CurrentState()
	if err != nil {
		return nil, err
	}
	status := map[string]any{
		"installed":        state.Version != "" && r.sidecar.Installed(state.Version),
		"version":          state.Version,
		"running":          r.sidecarProcess != nil,
		"latest":           "",
		"update_available": false,
	}
	if state.Version == "" {
		return status, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	release, err := r.sidecar.Latest(checkCtx)
	if err != nil {
		return status, nil
	}
	status["latest"] = release.Version
	status["update_available"] = release.Version != state.Version
	return status, nil
}

func (r *Runtime) sidecarInstall(ctx context.Context) (map[string]any, error) {
	r.sidecarMu.Lock()
	defer r.sidecarMu.Unlock()
	release, err := r.sidecar.Latest(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.sidecar.Install(ctx, release); err != nil {
		return nil, err
	}
	if err := r.sidecar.SaveVersion(release.Version); err != nil {
		return nil, err
	}
	if err := r.launchSidecar(ctx, release.Version); err != nil {
		return nil, err
	}
	return r.sidecarStatus(ctx)
}

// sidecarStart runs the installed version, for when it could not start with
// the node.
func (r *Runtime) sidecarStart(ctx context.Context) (map[string]any, error) {
	r.sidecarMu.Lock()
	defer r.sidecarMu.Unlock()
	state, err := r.sidecar.CurrentState()
	if err != nil {
		return nil, err
	}
	if state.Version == "" {
		return nil, fmt.Errorf("CLIProxyAPI is not installed")
	}
	if err := r.launchSidecar(ctx, state.Version); err != nil {
		return nil, err
	}
	return r.sidecarStatus(ctx)
}

func (r *Runtime) launchSidecar(ctx context.Context, version string) error {
	if r.sidecarProcess != nil {
		return nil
	}
	process, err := r.sidecar.Start(ctx, version)
	if err != nil {
		return err
	}
	r.sidecarProcess = process
	r.factory.SetSidecar(modelSidecarEndpoint(process))
	return nil
}

func (r *Runtime) sidecarCredentials(ctx context.Context) (map[string]any, error) {
	management, err := r.sidecarManagement()
	if err != nil {
		return nil, err
	}
	credentials, err := management.Credentials(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"credentials": credentials}, nil
}

func (r *Runtime) sidecarDeleteCredential(ctx context.Context, name string) (map[string]any, error) {
	if name == "" {
		return nil, fmt.Errorf("credential name is required")
	}
	management, err := r.sidecarManagement()
	if err != nil {
		return nil, err
	}
	if err := management.DeleteCredential(ctx, name); err != nil {
		return nil, err
	}
	return r.sidecarCredentials(ctx)
}

func (r *Runtime) sidecarUpdate(ctx context.Context) (map[string]any, error) {
	r.sidecarMu.Lock()
	defer r.sidecarMu.Unlock()
	if r.sidecarProcess == nil {
		return nil, fmt.Errorf("CLIProxyAPI is not running")
	}
	currentVersion := r.sidecarProcess.Version
	next, version, err := r.sidecar.Update(ctx, currentVersion, r.sidecarProcess)
	if next != nil {
		r.sidecarProcess = next
		r.factory.SetSidecar(modelSidecarEndpoint(next))
	}
	if err != nil {
		return nil, err
	}
	if version == currentVersion {
		return r.sidecarStatus(ctx)
	}
	return r.sidecarStatus(ctx)
}

func (r *Runtime) sidecarManagement() (*sidecar.Management, error) {
	if r.sidecarProcess == nil {
		return nil, fmt.Errorf("CLIProxyAPI is not running")
	}
	return &sidecar.Management{Process: r.sidecarProcess}, nil
}

func (r *Runtime) sidecarOAuthStart(ctx context.Context, provider string) (map[string]any, error) {
	management, err := r.sidecarManagement()
	if err != nil {
		return nil, err
	}
	start, err := management.StartOAuth(ctx, provider)
	if err != nil {
		return nil, err
	}
	return map[string]any{"url": start.URL, "state": start.State, "user_code": start.UserCode}, nil
}

func (r *Runtime) sidecarOAuthStatus(ctx context.Context, state string) (map[string]any, error) {
	management, err := r.sidecarManagement()
	if err != nil {
		return nil, err
	}
	return management.OAuthStatus(ctx, state)
}

func (r *Runtime) sidecarOAuthCallback(ctx context.Context, redirectURL string) (map[string]any, error) {
	management, err := r.sidecarManagement()
	if err != nil {
		return nil, err
	}
	return management.CompleteOAuth(ctx, redirectURL)
}

func (r *Runtime) sidecarOAuthCancel(ctx context.Context, state string) error {
	management, err := r.sidecarManagement()
	if err != nil {
		return err
	}
	return management.CancelOAuth(ctx, state)
}

func decodeParams(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	return nil
}
