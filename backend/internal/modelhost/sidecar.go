package modelhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/program"
	"github.com/minetake01/pod-harness/backend/internal/sidecar"
)

type SidecarStatus struct {
	program.Status
	Running bool `json:"running"`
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
		h.dropped(process)
	}()
}

func (h *Host) dropped(process *sidecar.Process) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.process != process {
		return
	}
	h.process = nil
	h.factory.SetSidecar(nil)
	h.config.Logger(fmt.Sprintf("[models] sidecar %s exited", process.Version))
}

// startInstalled leaves the other models usable when the sidecar does not start.
func (h *Host) startInstalled(ctx context.Context) {
	if h.sidecar.Version() == "" {
		return
	}
	if err := h.startSidecar(ctx); err != nil {
		h.config.Logger(fmt.Sprintf("[models] %v", err))
	}
	h.sidecar.CheckSoon()
}

func (h *Host) sidecarStatus() SidecarStatus {
	return SidecarStatus{Status: h.sidecar.Status(), Running: h.sidecarProcess() != nil}
}

func (h *Host) handleSidecar(ctx context.Context, operation string, raw json.RawMessage) (any, bool, error) {
	switch operation {
	case "sidecar_status":
		return h.sidecarStatus(), true, nil
	case "sidecar_check_update":
		_, err := h.sidecar.Check(ctx)
		return h.afterSidecar(err)
	case "sidecar_install":
		return h.afterSidecar(h.sidecar.Install("", h.installSidecar))
	case "sidecar_cancel":
		h.sidecar.Cancel()
		return h.afterSidecar(nil)
	case "sidecar_start":
		return h.afterSidecar(h.startSidecar(ctx))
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
			return nil, true, errors.New("モデルが指定されていません")
		}
		call = func(m *sidecar.Management) (any, error) {
			quotas, err := m.Quotas(ctx, params.Model)
			return map[string]any{"quotas": quotas}, err
		}
	case "sidecar_delete_credential":
		if params.Name == "" {
			return nil, true, errors.New("アカウントが指定されていません")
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
		return nil, true, errors.New("CLIProxyAPI が起動していません")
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
	return h.sidecarStatus(), true, nil
}

// installSidecar brings the sidecar to its newest version and starts it. The one
// that ran goes on when the new one does not.
func (h *Host) installSidecar(ctx context.Context, installation *program.Installation) error {
	release, err := h.sidecar.Check(ctx)
	if err != nil {
		return err
	}
	installation.Expect(release.Size)
	if err := h.sidecar.Update(ctx, release, installation.Part()); err != nil {
		return err
	}
	h.starting.Lock()
	if current := h.sidecarProcess(); current != nil && current.Version != release.Version {
		current.Stop()
		h.dropped(current)
	}
	h.starting.Unlock()
	// From here on it is only started again: without that, nothing would run.
	if err := h.startSidecar(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	if used := h.sidecar.Version(); used != release.Version {
		return fmt.Errorf("%s %s がログイン済みのアカウントでは起動しないため、%s に戻しました", h.sidecar.Name, release.Version, used)
	}
	return nil
}

func (h *Host) startSidecar(ctx context.Context) error {
	h.starting.Lock()
	defer h.starting.Unlock()
	if h.sidecarProcess() != nil {
		return nil
	}
	return h.sidecar.Run(func(version string) error { return h.launch(ctx, version) })
}

func (h *Host) launch(ctx context.Context, version string) error {
	process, err := h.sidecar.Start(ctx, version)
	if err != nil {
		return err
	}
	h.adopt(process)
	h.config.Logger(fmt.Sprintf("[models] sidecar %s ready at %s", version, process.BaseURL))
	return nil
}
