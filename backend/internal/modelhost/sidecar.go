package modelhost

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/sidecar"
)

type SidecarStatus struct {
	Installed       bool   `json:"installed"`
	Version         string `json:"version"`
	Running         bool   `json:"running"`
	Latest          string `json:"latest"`
	UpdateAvailable bool   `json:"update_available"`
}

func (h *Host) sidecarProcess() *sidecar.Process {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.process
}

// adopt makes a started process the one models are called through, and drops
// it again when it exits, whoever ended it.
func (h *Host) adopt(process *sidecar.Process) {
	h.mu.Lock()
	h.process = process
	h.factory.SetSidecar(&model.SidecarEndpoint{
		BaseURL: process.BaseURL + "/v1", APIKey: process.APIKey,
		SessionHeader: sidecar.SessionHeader, AccountOf: sidecar.AccountOf,
	})
	h.mu.Unlock()
	go func() {
		<-process.Exited()
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.process != process {
			return
		}
		h.process = nil
		h.factory.SetSidecar(nil)
		h.config.Logger(fmt.Sprintf("[models] sidecar %s exited", process.Version))
	}()
}

func (h *Host) startInstalled(ctx context.Context) {
	state, err := h.manager.CurrentState()
	if err != nil {
		h.config.Logger(fmt.Sprintf("[models] read sidecar state: %v", err))
		return
	}
	if state.Version == "" {
		return
	}
	process, err := h.manager.Start(ctx, state.Version)
	if err != nil {
		h.config.Logger(fmt.Sprintf("[models] sidecar start failed: %v", err))
		return
	}
	h.adopt(process)
	h.config.Logger(fmt.Sprintf("[models] sidecar %s ready on loopback port %d", process.Version, process.Port))
	// Only the check is automatic. Applying an update stays a person's action so
	// that a working login is never swapped underneath.
	go func() {
		checkCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := h.checkUpdate(checkCtx); err != nil {
			h.config.Logger(fmt.Sprintf("[models] sidecar update check failed: %v", err))
		}
	}()
}

func (h *Host) checkUpdate(ctx context.Context) error {
	release, err := h.manager.Latest(ctx)
	if err != nil {
		return err
	}
	h.setLatest(release.Version)
	return nil
}

func (h *Host) setLatest(version string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.latest = version
}

func (h *Host) sidecarStatus() (SidecarStatus, error) {
	state, err := h.manager.CurrentState()
	if err != nil {
		return SidecarStatus{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return SidecarStatus{
		Installed:       state.Version != "" && h.manager.Installed(state.Version),
		Version:         state.Version,
		Running:         h.process != nil,
		Latest:          h.latest,
		UpdateAvailable: state.Version != "" && h.latest != "" && h.latest != state.Version,
	}, nil
}

func (h *Host) handleSidecar(ctx context.Context, operation string, raw json.RawMessage) (any, bool, error) {
	switch operation {
	case "sidecar_status":
		status, err := h.sidecarStatus()
		return status, true, err
	case "sidecar_check_update":
		return h.afterSidecar(h.checkUpdate(ctx))
	case "sidecar_install":
		return h.afterSidecar(h.installSidecar(ctx))
	case "sidecar_start":
		return h.afterSidecar(h.startSidecar(ctx))
	case "sidecar_update":
		return h.afterSidecar(h.updateSidecar(ctx))
	}

	var params struct {
		Name        string `json:"name"`
		Provider    string `json:"provider"`
		State       string `json:"state"`
		RedirectURL string `json:"redirect_url"`
		Model       string `json:"model"`
	}
	if err := decode(raw, &params); err != nil {
		return nil, true, err
	}
	var call func(*sidecar.Management) (any, error)
	switch operation {
	case "sidecar_credentials":
		call = func(m *sidecar.Management) (any, error) { return credentials(ctx, m) }
	case "sidecar_quotas":
		if params.Model == "" {
			return nil, true, fmt.Errorf("model id is required")
		}
		call = func(m *sidecar.Management) (any, error) {
			quotas, err := m.Quotas(ctx, params.Model)
			return map[string]any{"quotas": quotas}, err
		}
	case "sidecar_delete_credential":
		if params.Name == "" {
			return nil, true, fmt.Errorf("credential name is required")
		}
		call = func(m *sidecar.Management) (any, error) {
			if err := m.DeleteCredential(ctx, params.Name); err != nil {
				return nil, err
			}
			return credentials(ctx, m)
		}
	case "sidecar_oauth_start":
		call = func(m *sidecar.Management) (any, error) {
			start, err := m.StartOAuth(ctx, params.Provider)
			return map[string]any{"url": start.URL, "state": start.State, "user_code": start.UserCode}, err
		}
	case "sidecar_oauth_status":
		call = func(m *sidecar.Management) (any, error) { return m.OAuthStatus(ctx, params.State) }
	case "sidecar_oauth_callback":
		call = func(m *sidecar.Management) (any, error) { return m.CompleteOAuth(ctx, params.RedirectURL) }
	case "sidecar_oauth_cancel":
		call = func(m *sidecar.Management) (any, error) {
			return map[string]any{"ok": true}, m.CancelOAuth(ctx, params.State)
		}
	default:
		return nil, false, nil
	}
	process := h.sidecarProcess()
	if process == nil {
		return nil, true, fmt.Errorf("CLIProxyAPI is not running")
	}
	result, err := call(&sidecar.Management{Process: process})
	return result, true, err
}

func credentials(ctx context.Context, management *sidecar.Management) (any, error) {
	list, err := management.Credentials(ctx)
	return map[string]any{"credentials": list}, err
}

func (h *Host) afterSidecar(err error) (any, bool, error) {
	if err != nil {
		return nil, true, err
	}
	status, err := h.sidecarStatus()
	return status, true, err
}

func (h *Host) installSidecar(ctx context.Context) error {
	h.starting.Lock()
	defer h.starting.Unlock()
	release, err := h.manager.Latest(ctx)
	if err != nil {
		return err
	}
	h.setLatest(release.Version)
	if err := h.manager.Install(ctx, release); err != nil {
		return err
	}
	if err := h.manager.SaveVersion(release.Version); err != nil {
		return err
	}
	return h.launch(ctx, release.Version)
}

func (h *Host) startSidecar(ctx context.Context) error {
	h.starting.Lock()
	defer h.starting.Unlock()
	state, err := h.manager.CurrentState()
	if err != nil {
		return err
	}
	if state.Version == "" {
		return fmt.Errorf("CLIProxyAPI is not installed")
	}
	return h.launch(ctx, state.Version)
}

func (h *Host) launch(ctx context.Context, version string) error {
	if h.sidecarProcess() != nil {
		return nil
	}
	process, err := h.manager.Start(ctx, version)
	if err != nil {
		return err
	}
	h.adopt(process)
	return nil
}

func (h *Host) updateSidecar(ctx context.Context) error {
	h.starting.Lock()
	defer h.starting.Unlock()
	current := h.sidecarProcess()
	if current == nil {
		return fmt.Errorf("CLIProxyAPI is not running")
	}
	next, _, err := h.manager.Update(ctx, current.Version, current)
	if next != nil && next != current {
		h.adopt(next)
	}
	return err
}
