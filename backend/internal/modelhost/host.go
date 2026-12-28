// Package modelhost owns what it takes to call models from one process: the
// stored credentials, the model catalog and the optional subscription sidecar.
// The node and the Hub each run their own.
package modelhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/sidecar"
)

type Config struct {
	// Dir holds the catalog cache and the sidecar.
	Dir          string
	SettingsPath string
	CatalogURL   string
	Logger       func(string)
}

type Host struct {
	config  Config
	factory *model.Factory
	catalog *model.Catalog
	manager *sidecar.Manager

	mu       sync.Mutex
	settings *model.Settings
	registry *model.Registry
	process  *sidecar.Process
	// latest is the newest sidecar release the last check found.
	latest string

	// changing serializes edits of the settings file, starting those of the
	// sidecar, which can take minutes.
	changing sync.Mutex
	starting sync.Mutex
}

// Open loads the settings and starts an installed sidecar. A missing catalog
// or a sidecar that does not start leaves the other models usable.
func Open(ctx context.Context, config Config) (*Host, error) {
	if config.Logger == nil {
		config.Logger = func(string) {}
	}
	settings, err := model.LoadSettings(config.SettingsPath)
	if err != nil {
		return nil, err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	catalog, err := model.LoadCatalogWithCache(fetchCtx, filepath.Join(config.Dir, "models.dev.json"), config.CatalogURL, nil)
	if err != nil {
		config.Logger(fmt.Sprintf("[models] models.dev catalog unavailable: %v", err))
		catalog = nil
	}
	registry, err := settings.BuildRegistry(catalog)
	if err != nil {
		return nil, err
	}
	host := &Host{
		config: config, catalog: catalog, settings: settings, registry: registry,
		factory: model.NewFactory(model.FactoryConfig{Settings: settings}),
		manager: sidecar.NewManager(filepath.Join(config.Dir, "sidecar")),
	}
	host.startInstalled(ctx)
	return host, nil
}

func (h *Host) Close() {
	h.mu.Lock()
	process := h.process
	h.mu.Unlock()
	if process != nil {
		_ = process.Stop()
	}
}

func (h *Host) Settings() *model.Settings {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.settings
}

func (h *Host) models() *model.Registry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.registry
}

func (h *Host) Client(ctx context.Context, reference model.Reference) (model.Client, error) {
	return h.factory.Client(ctx, reference)
}

// Ask makes one call to a chat model, and again after a temporary failure.
func (h *Host) Ask(ctx context.Context, request model.Request) (*model.Response, *model.Call, error) {
	client, err := h.Client(ctx, request.Model)
	if err != nil {
		return nil, nil, err
	}
	var response *model.Response
	var call *model.Call
	err = model.Retry(ctx, model.DefaultRetry, func() (err error) {
		response, call, err = model.Ask(ctx, client, request, nil)
		return err
	}, nil)
	if err != nil {
		return nil, nil, err
	}
	call.Charge(h.Price(call.Model))
	return response, call, nil
}

// Choose puts a question to a decision model, and again after a temporary
// failure.
func (h *Host) Choose(ctx context.Context, reference model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, *model.Call, error) {
	client, err := h.factory.DecisionClient(reference)
	if err != nil {
		return model.DecisionAnswer{}, nil, err
	}
	var answer model.DecisionAnswer
	call := &model.Call{Model: reference}
	err = model.Retry(ctx, model.DefaultRetry, func() (err error) {
		call.StartedAt = time.Now()
		answer, err = client.Choose(ctx, question)
		call.Duration = time.Since(call.StartedAt)
		return err
	}, nil)
	if err != nil {
		return model.DecisionAnswer{}, nil, err
	}
	call.Usage = answer.Usage
	call.Charge(h.Price(reference))
	return answer, call, nil
}

// Limits says what a request to the model may contain. It is nil for a model
// nothing is known about, which is then called without restrictions.
func (h *Host) Limits(reference model.Reference) *model.Capabilities {
	known, err := h.models().Resolve(reference)
	if err != nil {
		return nil
	}
	limits := known.Info.Capabilities
	if !known.Manual {
		// The catalog states what a model could write at most, not what a person
		// asked for; some providers reserve credit for whatever is requested.
		limits.MaxOutputTokens = 0
	}
	return &limits
}

// Price is what a call to the model costs; nil when that is unknown or nothing
// is charged per token.
func (h *Host) Price(reference model.Reference) *model.Price {
	return h.models().Price(reference)
}

// Usable accepts a reference when there is what it takes to call it. Whether the
// model exists is for the provider to say: the catalog misses some.
func (h *Host) Usable(value string) (model.Reference, error) {
	reference, err := model.ParseReference(value)
	if err != nil {
		return model.Reference{}, err
	}
	if _, err := h.factory.Client(context.Background(), reference); err != nil {
		return model.Reference{}, err
	}
	return reference, nil
}

// UsableDecision is Usable for a model that answers decision questions.
func (h *Host) UsableDecision(value string) (model.Reference, error) {
	reference, err := model.ParseReference(value)
	if err != nil {
		return model.Reference{}, err
	}
	if _, err := h.factory.DecisionClient(reference); err != nil {
		return model.Reference{}, err
	}
	return reference, nil
}

// Change edits the file rather than the settings in memory: the `auth` command
// may have changed it since. The next model call uses the new credentials.
func (h *Host) Change(edit func(*model.Settings) error) error {
	h.changing.Lock()
	defer h.changing.Unlock()
	settings, err := model.LoadSettings(h.config.SettingsPath)
	if err != nil {
		return err
	}
	if err := edit(settings); err != nil {
		return err
	}
	registry, err := settings.BuildRegistry(h.catalog)
	if err != nil {
		return err
	}
	if err := settings.Save(h.config.SettingsPath); err != nil {
		return err
	}
	h.mu.Lock()
	h.settings, h.registry = settings, registry
	h.mu.Unlock()
	h.factory.SetSettings(settings)
	return nil
}

type Entry struct {
	Provider       string   `json:"provider"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Images         bool     `json:"images"`
	ThinkingLevels []string `json:"thinking_levels"`
}

func entry(reference model.Reference, name string, capabilities model.Capabilities) Entry {
	return Entry{
		Provider: reference.Connection(), ID: reference.Model, Name: name,
		Images: capabilities.Images, ThinkingLevels: capabilities.ThinkingLevelsOf(reference),
	}
}

// Models lists what can be called now. A manual definition stands in for the
// catalog entry with the same reference, as it does when resolving.
func (h *Host) Models() []Entry {
	settings, registry := h.Settings(), h.models()
	entries := []Entry{}
	manual := map[model.Reference]bool{}
	for _, item := range settings.ManualModels {
		if item.Backend != model.BackendDirect {
			continue
		}
		reference := model.Reference{Backend: item.Backend, Provider: item.Provider, Model: item.Model}
		manual[reference] = true
		entries = append(entries, entry(reference, item.Name, item.Capabilities))
	}
	for _, provider := range model.Providers {
		if provider.CatalogID == "" || !settings.Providers[provider.ID].Configured(provider.ID) {
			continue
		}
		for _, info := range registry.ModelsFor(provider.CatalogID) {
			reference := model.Reference{Backend: model.BackendDirect, Provider: provider.ID, Model: info.ID}
			if !manual[reference] {
				entries = append(entries, entry(reference, info.Name, info.Capabilities))
			}
		}
	}
	return append(entries, h.sidecarModels(registry)...)
}

// sidecarModels keeps the sidecar in the reference, so an outage can never
// fall back to an API key of the same provider.
func (h *Host) sidecarModels(registry *model.Registry) []Entry {
	process := h.sidecarProcess()
	if process == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, err := process.ListModels(ctx)
	if err != nil {
		h.config.Logger(fmt.Sprintf("[models] list sidecar models: %v", err))
		return nil
	}
	entries := make([]Entry, 0, len(models))
	for _, item := range models {
		reference := model.Reference{Backend: model.BackendSidecar, Provider: sidecarProvider(item), Model: item.ID}
		name, capabilities := item.ID, model.Capabilities{Tools: true, Images: true}
		if known, err := registry.Resolve(reference); err == nil {
			name, capabilities = known.Info.Name, known.Info.Capabilities
		}
		entries = append(entries, entry(reference, name, capabilities))
	}
	return entries
}

// Connection is what a model id can be entered for by hand.
type Connection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Connections lists what can be called now, for chat or for decision questions.
func (h *Host) Connections(decision bool) []Connection {
	if decision {
		return h.connections(h.UsableDecision)
	}
	return h.connections(h.Usable)
}

// TranscriptionConnections lists those that can turn speech into text now.
func (h *Host) TranscriptionConnections() []Connection {
	return h.connections(func(value string) (model.Reference, error) {
		reference, err := model.ParseReference(value)
		if err == nil {
			_, _, err = h.Transcriber(context.Background(), reference)
		}
		return reference, err
	})
}

func (h *Host) Transcriber(ctx context.Context, reference model.Reference) (model.Transcriber, model.Transcription, error) {
	return h.factory.Transcriber(ctx, reference)
}

func (h *Host) connections(usable func(string) (model.Reference, error)) []Connection {
	connections := []Connection{}
	add := func(backend model.Backend, provider, name string) {
		reference := model.Reference{Backend: backend, Provider: provider, Model: "any"}
		if _, err := usable(reference.String()); err == nil {
			connections = append(connections, Connection{ID: reference.Connection(), Name: name})
		}
	}
	for _, provider := range model.Providers {
		add(model.BackendDirect, provider.ID, provider.Name)
	}
	add(model.BackendSidecar, sidecarProvider(sidecar.Model{}), "CLIProxyAPI")
	return connections
}

// DecisionModels lists the models that answer decision questions. An error comes
// with the models of the providers that did answer.
func (h *Host) DecisionModels(ctx context.Context) ([]Entry, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, err := h.factory.DecisionModels(ctx)
	entries := make([]Entry, 0, len(models))
	for _, item := range models {
		entries = append(entries, entry(item.Reference, item.Name, model.Capabilities{}))
	}
	process := h.sidecarProcess()
	if process == nil {
		return entries, err
	}
	deciding, sidecarErr := process.ListDecisionModels(ctx)
	for _, item := range deciding {
		reference := model.Reference{Backend: model.BackendSidecar, Provider: sidecarProvider(item), Model: item.ID}
		entries = append(entries, entry(reference, item.ID, model.Capabilities{}))
	}
	return entries, errors.Join(err, sidecarErr)
}

func sidecarProvider(item sidecar.Model) string {
	if item.OwnedBy == "" {
		return "cliproxyapi"
	}
	return item.OwnedBy
}

type ProviderView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Configured bool   `json:"configured"`
	HasAPIKey  bool   `json:"has_api_key"`
	// CustomEndpoint says that the provider also takes a base URL and headers.
	CustomEndpoint bool     `json:"custom_endpoint"`
	BaseURL        string   `json:"base_url"`
	HeaderNames    []string `json:"header_names"`
}

// View never carries a credential: it says that a key or a header is stored,
// not what it is.
type View struct {
	Providers    []ProviderView      `json:"providers"`
	ManualModels []model.ManualModel `json:"manual_models"`
}

func (h *Host) View() View {
	settings := h.Settings()
	view := View{ManualModels: append([]model.ManualModel{}, settings.ManualModels...)}
	for _, provider := range model.Providers {
		credential := settings.Providers[provider.ID]
		headers := []string{}
		for name := range credential.Headers {
			headers = append(headers, name)
		}
		sort.Strings(headers)
		view.Providers = append(view.Providers, ProviderView{
			ID: provider.ID, Name: provider.Name, Configured: credential.Configured(provider.ID),
			HasAPIKey: credential.APIKey != "", CustomEndpoint: provider.Custom(),
			BaseURL: credential.BaseURL, HeaderNames: headers,
		})
	}
	return view
}

// Handle runs one management operation a person asked for. It reports false
// for an operation that is not the host's.
func (h *Host) Handle(ctx context.Context, operation string, raw json.RawMessage) (any, bool, error) {
	var result any
	var err error
	switch operation {
	case "set_provider":
		result, err = h.setProvider(raw)
	case "remove_provider":
		result, err = h.removeProvider(raw)
	case "set_manual_model":
		result, err = h.setManualModel(raw)
	case "remove_manual_model":
		result, err = h.removeManualModel(raw)
	default:
		return h.handleSidecar(ctx, operation, raw)
	}
	return result, true, err
}

func decode(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	return nil
}

// setProvider keeps a stored key or header set when the request leaves it out,
// because the GUI cannot send back a value it was never shown.
func (h *Host) setProvider(raw json.RawMessage) (any, error) {
	var params struct {
		Provider string             `json:"provider"`
		APIKey   *string            `json:"api_key"`
		BaseURL  string             `json:"base_url"`
		Headers  *map[string]string `json:"headers"`
	}
	if err := decode(raw, &params); err != nil {
		return nil, err
	}
	provider, ok := model.FindProvider(params.Provider)
	if !ok {
		return nil, fmt.Errorf("provider %q is not a direct model provider", params.Provider)
	}
	custom := provider.Custom()
	baseURL := strings.TrimSpace(params.BaseURL)
	if !custom && (baseURL != "" || params.Headers != nil) {
		return nil, fmt.Errorf("provider %q takes only an API key", params.Provider)
	}
	if baseURL != "" {
		parsed, err := url.Parse(baseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("base URL must be an http or https URL, got %q", baseURL)
		}
	}
	err := h.Change(func(settings *model.Settings) error {
		credential := settings.Providers[params.Provider]
		credential.BaseURL = baseURL
		if params.APIKey != nil {
			credential.APIKey = strings.TrimSpace(*params.APIKey)
		}
		if !custom {
			credential.Headers = nil
		} else if params.Headers != nil {
			credential.Headers = *params.Headers
		}
		if !credential.Configured(params.Provider) {
			if custom {
				return fmt.Errorf("provider %q needs a base URL", params.Provider)
			}
			return fmt.Errorf("provider %q needs an API key", params.Provider)
		}
		settings.Providers[params.Provider] = credential
		return nil
	})
	return h.View(), err
}

func (h *Host) removeProvider(raw json.RawMessage) (any, error) {
	var params struct {
		Provider string `json:"provider"`
	}
	if err := decode(raw, &params); err != nil {
		return nil, err
	}
	err := h.Change(func(settings *model.Settings) error {
		if _, ok := settings.Providers[params.Provider]; !ok {
			return fmt.Errorf("provider %q has no stored credential", params.Provider)
		}
		delete(settings.Providers, params.Provider)
		return nil
	})
	return h.View(), err
}

func sameModel(provider, id string) func(model.ManualModel) bool {
	return func(manual model.ManualModel) bool {
		return manual.Backend == model.BackendDirect && manual.Provider == provider && manual.Model == id
	}
}

func (h *Host) setManualModel(raw json.RawMessage) (any, error) {
	manual := model.ManualModel{}
	if err := decode(raw, &manual); err != nil {
		return nil, err
	}
	manual.Backend = model.BackendDirect
	manual.Model = strings.TrimSpace(manual.Model)
	if _, ok := model.FindProvider(manual.Provider); !ok {
		return nil, fmt.Errorf("provider %q is not a direct model provider", manual.Provider)
	}
	if manual.Model == "" {
		return nil, fmt.Errorf("model id is required")
	}
	if manual.Name == "" {
		manual.Name = manual.Model
	}
	err := h.Change(func(settings *model.Settings) error {
		if index := slices.IndexFunc(settings.ManualModels, sameModel(manual.Provider, manual.Model)); index >= 0 {
			settings.ManualModels[index] = manual
		} else {
			settings.ManualModels = append(settings.ManualModels, manual)
		}
		return nil
	})
	return h.View(), err
}

func (h *Host) removeManualModel(raw json.RawMessage) (any, error) {
	var params struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if err := decode(raw, &params); err != nil {
		return nil, err
	}
	err := h.Change(func(settings *model.Settings) error {
		index := slices.IndexFunc(settings.ManualModels, sameModel(params.Provider, params.Model))
		if index < 0 {
			return fmt.Errorf("model %s/%s is not manually configured", params.Provider, params.Model)
		}
		settings.ManualModels = slices.Delete(settings.ManualModels, index, index+1)
		return nil
	})
	return h.View(), err
}
