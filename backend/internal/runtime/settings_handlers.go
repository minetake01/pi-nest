package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

// nodeSettings is what the GUI saved for this node. ApprovalMode and
// SessionMonitor stay unset until someone saves them, so saving a default
// model does not freeze the values the environment supplies.
type nodeSettings struct {
	DefaultModel   string              `json:"default_model"`
	ThinkingLevel  string              `json:"thinking_level"`
	ApprovalMode   config.ApprovalMode `json:"approval_mode,omitempty"`
	SessionMonitor *monitorSettings    `json:"session_monitor,omitempty"`
}

// monitorSettings has an empty Type while the monitor is off.
type monitorSettings struct {
	Type       string `json:"type"`
	Model      string `json:"model"`
	IntervalMS int64  `json:"interval_ms"`
}

func (r *Runtime) nodeConfig() nodeSettings {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nodeCfg
}

func (r *Runtime) approvalMode() config.ApprovalMode {
	if saved := r.nodeConfig().ApprovalMode; saved != "" {
		return saved
	}
	return r.config.ApprovalMode
}

func (r *Runtime) monitorConfig() monitorSettings {
	if saved := r.nodeConfig().SessionMonitor; saved != nil {
		return *saved
	}
	return monitorSettings{
		Type:       r.config.SessionMonitorType,
		Model:      r.config.SessionMonitorModel,
		IntervalMS: r.config.SessionMonitorInterval.Milliseconds(),
	}
}

func (r *Runtime) settingsPath() string {
	return filepath.Join(r.config.StateDir, "node-settings.json")
}

func (r *Runtime) loadNodeSettings() error {
	settings := nodeSettings{}
	raw, err := os.ReadFile(r.settingsPath())
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read node settings: %w", err)
	}
	if err == nil {
		if err := json.Unmarshal(raw, &settings); err != nil {
			return fmt.Errorf("parse node settings: %w", err)
		}
	}
	if settings.ApprovalMode != "" {
		if _, err := config.ParseApprovalMode(string(settings.ApprovalMode)); err != nil {
			return fmt.Errorf("node settings: %w", err)
		}
	}
	if settings.ThinkingLevel == "" {
		settings.ThinkingLevel = "medium"
	}
	r.nodeCfg = settings
	return nil
}

// changeNodeSettings saves the edited settings before they take effect, so a
// failed write leaves the running node on what the file says.
func (r *Runtime) changeNodeSettings(edit func(*nodeSettings)) error {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	settings := r.nodeConfig()
	edit(&settings)
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.settingsPath()), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(r.settingsPath()), "node-settings-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, r.settingsPath()); err != nil {
		return err
	}
	r.mu.Lock()
	r.nodeCfg = settings
	r.mu.Unlock()
	return nil
}

// settingsView joins the node's own settings with those of its models.
func (r *Runtime) settingsView() map[string]any {
	view := r.models.View()
	judge := ""
	if reference := r.models.Settings().JudgeModel; reference != nil {
		judge = reference.ProtocolString()
	}
	return map[string]any{
		"approval_mode":   r.approvalMode(),
		"judge_model":     judge,
		"session_monitor": r.monitorConfig(),
		"providers":       view.Providers,
		"manual_models":   view.ManualModels,
	}
}

// handleUpdateSettings changes only the fields that are present. Everything is
// validated before the first write.
func (r *Runtime) handleUpdateSettings(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		ApprovalMode   *string          `json:"approval_mode"`
		JudgeModel     *string          `json:"judge_model"`
		SessionMonitor *monitorSettings `json:"session_monitor"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	var mode config.ApprovalMode
	if params.ApprovalMode != nil {
		parsed, err := config.ParseApprovalMode(*params.ApprovalMode)
		if err != nil {
			return nil, err
		}
		mode = parsed
	}
	if params.SessionMonitor != nil {
		if err := r.validateMonitor(params.SessionMonitor); err != nil {
			return nil, err
		}
	}
	var judge *model.Reference
	if params.JudgeModel != nil && *params.JudgeModel != "" {
		reference, err := r.models.Usable(*params.JudgeModel)
		if err != nil {
			return nil, err
		}
		judge = &reference
	}

	if params.JudgeModel != nil {
		if err := r.models.Change(func(settings *model.Settings) error {
			settings.JudgeModel = judge
			return nil
		}); err != nil {
			return nil, err
		}
	}
	if params.ApprovalMode != nil || params.SessionMonitor != nil {
		if err := r.changeNodeSettings(func(settings *nodeSettings) {
			if params.ApprovalMode != nil {
				settings.ApprovalMode = mode
			}
			if params.SessionMonitor != nil {
				settings.SessionMonitor = params.SessionMonitor
			}
		}); err != nil {
			return nil, err
		}
	}
	if params.ApprovalMode != nil && r.transport != nil {
		if err := r.transport.PublishStatus(ctx); err != nil {
			return nil, err
		}
	}
	return r.settingsView(), nil
}

func (r *Runtime) validateMonitor(monitor *monitorSettings) error {
	switch monitor.Type {
	case "":
		return nil
	case "llm":
		if _, err := r.models.Usable(monitor.Model); err != nil {
			return err
		}
	case "decision":
		// Decision models answer another endpoint and are not in the chat
		// catalog, so only the route to them can be checked.
		reference, err := model.ParseReference(monitor.Model)
		if err != nil {
			return err
		}
		if _, err := r.models.DecisionClient(context.Background(), reference); err != nil {
			return err
		}
	default:
		return fmt.Errorf("session monitor type must be llm or decision, got %q", monitor.Type)
	}
	if monitor.IntervalMS < time.Second.Milliseconds() {
		return fmt.Errorf("session monitor interval must be at least 1000 ms")
	}
	return nil
}
