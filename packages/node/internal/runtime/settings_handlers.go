package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/node/internal/config"
	"github.com/minetake01/pi-nest/node/internal/model"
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

var directProviders = []struct{ id, name string }{
	{model.ProviderOpenAI, "OpenAI"},
	{model.ProviderAnthropic, "Anthropic"},
	{model.ProviderGoogle, "Google Gemini"},
	{model.ProviderOpenRouter, "OpenRouter"},
	{model.ProviderOpenCodeGo, "OpenCode Go"},
	{model.ProviderFireworks, "Fireworks"},
	{model.ProviderOpenAICompatible, "OpenAI-compatible"},
}

func isDirectProvider(id string) bool {
	for _, provider := range directProviders {
		if provider.id == id {
			return true
		}
	}
	return false
}

func (r *Runtime) nodeConfig() nodeSettings {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nodeCfg
}

func (r *Runtime) modelSettings() *model.Settings {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settings
}

func (r *Runtime) modelRegistry() *model.Registry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registry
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

// changeModelSettings edits the file rather than the settings in memory: the
// `auth` command may have changed it since the node started. Sessions pick the
// new credentials up at their next model call.
func (r *Runtime) changeModelSettings(edit func(*model.Settings) error) error {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	settings, err := model.LoadSettings(r.config.ModelSettingsPath)
	if err != nil {
		return err
	}
	if err := edit(settings); err != nil {
		return err
	}
	registry, err := settings.BuildRegistry(r.catalog)
	if err != nil {
		return err
	}
	if err := settings.Save(r.config.ModelSettingsPath); err != nil {
		return err
	}
	r.mu.Lock()
	r.settings = settings
	r.registry = registry
	r.mu.Unlock()
	r.factory.SetSettings(settings)
	return nil
}

// usableModel accepts a reference only when the node knows the model and has
// what it takes to call it. The sidecar is the authority on its own models,
// many of which models.dev does not list.
func (r *Runtime) usableModel(value string) (model.Reference, error) {
	reference, err := model.ParseReference(value)
	if err != nil {
		return model.Reference{}, err
	}
	if reference.Backend == model.BackendDirect {
		if _, err := r.modelRegistry().Resolve(reference); err != nil {
			return model.Reference{}, err
		}
	}
	if _, err := r.factory.Client(context.Background(), reference); err != nil {
		return model.Reference{}, err
	}
	return reference, nil
}

// settingsView never carries a credential: it says that a key or a header is
// stored, not what it is.
func (r *Runtime) settingsView() map[string]any {
	settings := r.modelSettings()
	providers := make([]map[string]any, 0, len(directProviders))
	for _, provider := range directProviders {
		credential := settings.Providers[provider.id]
		headers := make([]string, 0, len(credential.Headers))
		for name := range credential.Headers {
			headers = append(headers, name)
		}
		sort.Strings(headers)
		providers = append(providers, map[string]any{
			"id":           provider.id,
			"name":         provider.name,
			"configured":   credential.Configured(provider.id),
			"has_api_key":  credential.APIKey != "",
			"base_url":     credential.BaseURL,
			"header_names": headers,
		})
	}
	manual := settings.ManualModels
	if manual == nil {
		manual = []model.ManualModel{}
	}
	judge := ""
	if settings.JudgeModel != nil {
		judge = settings.JudgeModel.ProtocolString()
	}
	return map[string]any{
		"approval_mode":   r.approvalMode(),
		"judge_model":     judge,
		"session_monitor": r.monitorConfig(),
		"providers":       providers,
		"manual_models":   manual,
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
		reference, err := r.usableModel(*params.JudgeModel)
		if err != nil {
			return nil, err
		}
		judge = &reference
	}

	if params.JudgeModel != nil {
		if err := r.changeModelSettings(func(settings *model.Settings) error {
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
		if _, err := r.usableModel(monitor.Model); err != nil {
			return err
		}
	case "decision":
		// Decision models answer another endpoint and are not in the chat
		// catalog, so only the route to them can be checked.
		reference, err := model.ParseReference(monitor.Model)
		if err != nil {
			return err
		}
		if _, err := r.factory.DecisionClient(context.Background(), reference); err != nil {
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

// handleSetProvider keeps a stored key or header set when the request leaves
// it out, because the GUI cannot send back a value it was never shown.
func (r *Runtime) handleSetProvider(raw json.RawMessage) (any, error) {
	var params struct {
		Provider string             `json:"provider"`
		APIKey   *string            `json:"api_key"`
		BaseURL  string             `json:"base_url"`
		Headers  *map[string]string `json:"headers"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if !isDirectProvider(params.Provider) {
		return nil, fmt.Errorf("provider %q is not a direct model provider", params.Provider)
	}
	baseURL := strings.TrimSpace(params.BaseURL)
	if baseURL != "" {
		parsed, err := url.Parse(baseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("base URL must be an http or https URL, got %q", baseURL)
		}
	}
	err := r.changeModelSettings(func(settings *model.Settings) error {
		credential := settings.Providers[params.Provider]
		credential.BaseURL = baseURL
		if params.APIKey != nil {
			credential.APIKey = strings.TrimSpace(*params.APIKey)
		}
		if params.Headers != nil {
			credential.Headers = *params.Headers
		}
		if !credential.Configured(params.Provider) {
			if params.Provider == model.ProviderOpenAICompatible {
				return fmt.Errorf("provider %q needs a base URL", params.Provider)
			}
			return fmt.Errorf("provider %q needs an API key", params.Provider)
		}
		settings.Providers[params.Provider] = credential
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.settingsView(), nil
}

func (r *Runtime) handleRemoveProvider(raw json.RawMessage) (any, error) {
	var params struct {
		Provider string `json:"provider"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	err := r.changeModelSettings(func(settings *model.Settings) error {
		if _, ok := settings.Providers[params.Provider]; !ok {
			return fmt.Errorf("provider %q has no stored credential", params.Provider)
		}
		delete(settings.Providers, params.Provider)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.settingsView(), nil
}

func sameModel(provider, id string) func(model.ManualModel) bool {
	return func(manual model.ManualModel) bool {
		return manual.Backend == model.BackendDirect && manual.Provider == provider && manual.Model == id
	}
}

func (r *Runtime) handleSetManualModel(raw json.RawMessage) (any, error) {
	manual := model.ManualModel{}
	if err := decodeParams(raw, &manual); err != nil {
		return nil, err
	}
	manual.Backend = model.BackendDirect
	manual.Model = strings.TrimSpace(manual.Model)
	if !isDirectProvider(manual.Provider) {
		return nil, fmt.Errorf("provider %q is not a direct model provider", manual.Provider)
	}
	if manual.Model == "" {
		return nil, fmt.Errorf("model id is required")
	}
	if manual.Name == "" {
		manual.Name = manual.Model
	}
	err := r.changeModelSettings(func(settings *model.Settings) error {
		if index := slices.IndexFunc(settings.ManualModels, sameModel(manual.Provider, manual.Model)); index >= 0 {
			settings.ManualModels[index] = manual
		} else {
			settings.ManualModels = append(settings.ManualModels, manual)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.settingsView(), nil
}

func (r *Runtime) handleRemoveManualModel(raw json.RawMessage) (any, error) {
	var params struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	err := r.changeModelSettings(func(settings *model.Settings) error {
		index := slices.IndexFunc(settings.ManualModels, sameModel(params.Provider, params.Model))
		if index < 0 {
			return fmt.Errorf("model %s/%s is not manually configured", params.Provider, params.Model)
		}
		settings.ManualModels = slices.Delete(settings.ManualModels, index, index+1)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.settingsView(), nil
}
