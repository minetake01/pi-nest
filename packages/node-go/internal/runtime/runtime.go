package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/node-go/internal/agent"
	"github.com/minetake01/pi-nest/node-go/internal/approval"
	"github.com/minetake01/pi-nest/node-go/internal/config"
	"github.com/minetake01/pi-nest/node-go/internal/definitions"
	"github.com/minetake01/pi-nest/node-go/internal/harness"
	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/identity"
	"github.com/minetake01/pi-nest/node-go/internal/mcptools"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/project"
	"github.com/minetake01/pi-nest/node-go/internal/sessionmonitor"
	"github.com/minetake01/pi-nest/node-go/internal/sidecar"
	"github.com/minetake01/pi-nest/node-go/internal/skills"
	"github.com/minetake01/pi-nest/node-go/internal/snapshot"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
	"github.com/minetake01/pi-nest/node-go/internal/transport"
)

type nodeSettings struct {
	DefaultModel  string `json:"default_model"`
	ThinkingLevel string `json:"thinking_level"`
}

type liveSession struct {
	session  *agent.Session
	recorder *hub.Recorder
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	steer    []string

	monitor        *sessionmonitor.Monitor
	monitorThought string
	monitorTools   []sessionmonitor.ToolUse
}

type Runtime struct {
	config    config.Config
	logger    func(string)
	client    *hub.Client
	transport *transport.Transport
	identity  *identity.Store
	sessions  *agent.SessionStore
	snapshots *snapshot.Store
	settings  *model.Settings
	registry  *model.Registry
	factory   *model.Factory
	toolbox   *tools.Registry
	projects  *project.Resolver

	mu             sync.Mutex
	live           map[string]*liveSession
	nodeCfg        nodeSettings
	pending        map[string]chan approval.Decision
	mcpConns       []*mcptools.Connection
	sidecar        *sidecar.Manager
	sidecarProcess *sidecar.Process
	mcpToolNames   []string
	mcpMu          sync.Mutex
	sidecarMu      sync.Mutex
}

func New(cfg config.Config, logger func(string)) *Runtime {
	if logger == nil {
		logger = func(string) {}
	}
	return &Runtime{config: cfg, logger: logger, live: map[string]*liveSession{}, pending: map[string]chan approval.Decision{}}
}

func (r *Runtime) Start(ctx context.Context) error {
	store, err := identity.Open(r.config.StateDir)
	if err != nil {
		return err
	}
	r.identity = store
	r.client = hub.NewClient(r.config.HubURL, r.config.HubToken, nil)

	r.snapshots, err = snapshot.Open(filepath.Join(r.config.StateDir, "snapshots"))
	if err != nil {
		return err
	}
	r.snapshots.SetUploader(func(ctx context.Context, digest snapshot.Digest, data []byte) error {
		return r.client.PutSnapshot(ctx, digest.String(), data)
	})
	r.sessions, err = agent.OpenSessionStore(filepath.Join(r.config.StateDir, "sessions"))
	if err != nil {
		return err
	}
	r.settings, err = model.LoadSettings(r.config.ModelSettingsPath)
	if err != nil {
		return err
	}
	if r.config.SessionMonitorBaseURL != "" {
		if r.settings.Providers == nil {
			r.settings.Providers = map[string]model.ProviderCredential{}
		}
		r.settings.Providers["session-monitor"] = model.ProviderCredential{
			APIKey: r.config.SessionMonitorAPIKey, BaseURL: r.config.SessionMonitorBaseURL,
		}
	}
	catalog, catalogErr := model.LoadCatalogWithCache(ctx, filepath.Join(r.config.StateDir, "models.dev.json"), r.config.ModelsDevURL, nil)
	if catalogErr != nil {
		r.logger(fmt.Sprintf("[node] models.dev catalog unavailable: %v", catalogErr))
		catalog = nil
	}
	r.registry, err = r.settings.BuildRegistry(catalog)
	if err != nil {
		return err
	}
	r.factory = model.NewFactory(model.FactoryConfig{Settings: r.settings})
	r.startSidecar(ctx)

	shellName := tools.ShellNameForOS(r.config.HostOS)
	shell, err := tools.NewShellTool(shellName)
	if err != nil {
		return err
	}
	r.toolbox = tools.NewRegistry(tools.ReadTool{}, tools.WriteTool{}, tools.EditTool{}, shell)
	for _, tool := range harness.NewTools(r.client) {
		r.toolbox.Register(tool)
	}
	r.projects = project.NewResolver(r.client, filepath.Join(r.config.StateDir, "projects.json"))
	if err := r.loadNodeSettings(); err != nil {
		return err
	}
	r.syncDefinitions(ctx)
	r.loadMCPServers(ctx)

	wsURL, err := r.config.WebSocketURL()
	if err != nil {
		return err
	}
	tr, err := transport.New(transport.Options{
		URL:    wsURL,
		Token:  r.config.HubToken,
		NodeID: r.config.NodeID,
		HostOS: r.config.HostOS,
		NextEpoch: func() (uint64, error) {
			return r.identity.NextEpoch()
		},
		GetProjects: r.knownProjects,
		GetConfig: func() transport.RuntimeConfig {
			return transport.RuntimeConfig{ApprovalMode: string(r.config.ApprovalMode), GuardAllow: []string{}}
		},
		OnRequest:      r.handleRequest,
		OnNotification: r.handleNotification,
		Logger:         r.logger,
	})
	if err != nil {
		return err
	}
	r.transport = tr
	return tr.Start(ctx)
}

func (r *Runtime) Stop() {
	r.mu.Lock()
	for _, live := range r.live {
		live.mu.Lock()
		if live.cancel != nil {
			live.cancel()
		}
		live.mu.Unlock()
	}
	r.mu.Unlock()
	for _, connection := range r.mcpConns {
		_ = connection.Close()
	}
	if r.sidecarProcess != nil {
		_ = r.sidecarProcess.Stop()
	}
	if r.transport != nil {
		r.transport.Stop()
	}
}

// startSidecar launches CLIProxyAPI only when a version has been installed and
// recorded. The sidecar stays optional: a missing install or a failed start
// leaves the node usable for direct API-key models.
func (r *Runtime) startSidecar(ctx context.Context) {
	r.sidecar = sidecar.NewManager(filepath.Join(r.config.StateDir, "sidecar"))
	state, err := r.sidecar.CurrentState()
	if err != nil {
		r.logger(fmt.Sprintf("[node] read sidecar state: %v", err))
		return
	}
	if state.Version == "" {
		return
	}
	if !r.sidecar.Installed(state.Version) {
		r.logger(fmt.Sprintf("[node] sidecar version %s is recorded but not installed", state.Version))
		return
	}
	process, err := r.sidecar.Start(ctx, state.Version)
	if err != nil {
		r.logger(fmt.Sprintf("[node] sidecar start failed: %v", err))
		return
	}
	r.sidecarProcess = process
	r.factory.SetSidecar(&model.SidecarEndpoint{
		BaseURL: process.BaseURL + "/v1",
		APIKey:  process.APIKey,
	})
	r.logger(fmt.Sprintf("[node] sidecar %s ready on loopback port %d", process.Version, process.Port))
	// Checking for a newer release is the only automatic update step; applying
	// it stays a GUI action so a working login is never swapped underneath.
	go func() {
		checkCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		release, err := r.sidecar.Latest(checkCtx)
		if err != nil {
			r.logger(fmt.Sprintf("[node] sidecar update check failed: %v", err))
			return
		}
		if release.Version != state.Version {
			r.logger(fmt.Sprintf("[node] sidecar update available: %s (installed %s)", release.Version, state.Version))
		}
	}()
}

// loadMCPServers connects the Hub-distributed MCP server definitions cached on
// this node. A server that fails to start is logged and skipped; it must not
// take the whole node down.
// syncDefinitions fetches the Hub-owned skill and MCP definitions and writes
// them into the node state. It is called at startup and again whenever the Hub
// announces a change.
func (r *Runtime) syncDefinitions(ctx context.Context) {
	data, err := r.client.Definitions(ctx)
	if err != nil {
		r.logger(fmt.Sprintf("[node] fetch Hub definitions: %v", err))
		return
	}
	if err := definitions.Apply(ctx, data, r.config.StateDir, r.logger); err != nil {
		r.logger(fmt.Sprintf("[node] apply Hub definitions: %v", err))
	}
}

func (r *Runtime) handleNotification(method string, _ json.RawMessage) {
	if method != "definitions.changed" {
		return
	}
	r.mcpMu.Lock()
	defer r.mcpMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r.syncDefinitions(ctx)
	r.reloadMCPServers(ctx)
}

// reloadMCPServers drops the old MCP connections and tools and connects the
// definitions that were just synced. The next model request sees the new tool
// list; a running tool call is not interrupted.
func (r *Runtime) reloadMCPServers(ctx context.Context) {
	for _, connection := range r.mcpConns {
		_ = connection.Close()
	}
	r.mcpConns = nil
	for _, name := range r.mcpToolNames {
		r.toolbox.Remove(name)
	}
	r.mcpToolNames = nil
	r.loadMCPServers(ctx)
}

func (r *Runtime) loadMCPServers(ctx context.Context) {
	path := filepath.Join(r.config.StateDir, "mcp-servers.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			r.logger(fmt.Sprintf("[node] read MCP server definitions: %v", err))
		}
		return
	}
	var servers []mcptools.ServerConfig
	if err := json.Unmarshal(raw, &servers); err != nil {
		r.logger(fmt.Sprintf("[node] parse MCP server definitions: %v", err))
		return
	}
	for _, server := range servers {
		connection, err := mcptools.Connect(ctx, server, nil)
		if err != nil {
			r.logger(fmt.Sprintf("[node] MCP server %s unavailable: %v", server.Server, err))
			continue
		}
		adapters, err := connection.ToolAdapters(ctx)
		if err != nil {
			r.logger(fmt.Sprintf("[node] MCP server %s tools unavailable: %v", server.Server, err))
			_ = connection.Close()
			continue
		}
		for _, adapter := range adapters {
			r.toolbox.Register(adapter)
			r.mcpToolNames = append(r.mcpToolNames, adapter.Name())
		}
		r.mcpConns = append(r.mcpConns, connection)
		r.logger(fmt.Sprintf("[node] MCP server %s: %d tools", server.Server, len(adapters)))
	}
}

func (r *Runtime) knownProjects(context.Context) ([]transport.Project, error) {
	entries, err := r.projects.Known(context.Background())
	if err != nil {
		return nil, err
	}
	result := make([]transport.Project, 0, len(entries))
	for _, entry := range entries {
		path := entry.LocalPath
		result = append(result, transport.Project{ProjectID: entry.ProjectID, LocalPath: &path})
	}
	return result, nil
}

func (r *Runtime) settingsPath() string {
	return filepath.Join(r.config.StateDir, "node-settings.json")
}

func (r *Runtime) loadNodeSettings() error {
	raw, err := os.ReadFile(r.settingsPath())
	if err != nil {
		if os.IsNotExist(err) {
			r.nodeCfg = nodeSettings{ThinkingLevel: "medium"}
			return nil
		}
		return fmt.Errorf("read node settings: %w", err)
	}
	var settings nodeSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		return fmt.Errorf("parse node settings: %w", err)
	}
	if settings.ThinkingLevel == "" {
		settings.ThinkingLevel = "medium"
	}
	r.nodeCfg = settings
	return nil
}

func (r *Runtime) saveNodeSettings() error {
	data, err := json.MarshalIndent(r.nodeCfg, "", "  ")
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
	return os.Rename(tempPath, r.settingsPath())
}

func (r *Runtime) liveSession(sessionID string) (*liveSession, error) {
	r.mu.Lock()
	live := r.live[sessionID]
	r.mu.Unlock()
	if live != nil {
		return live, nil
	}
	session, err := r.sessions.Load(sessionID)
	if err != nil {
		return nil, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	git := project.InspectGit(session.Cwd)
	recorder := &hub.Recorder{
		Client:    r.client,
		SessionID: session.SessionID,
		NodeID:    r.config.NodeID,
		HostOS:    r.config.HostOS,
		ProjectID: session.ProjectID,
		GitHead:   git.Head,
	}
	live = &liveSession{session: session, recorder: recorder}
	if r.config.SessionMonitorType != "" {
		reference, err := model.ParseReference(r.config.SessionMonitorModel)
		if err != nil {
			return nil, fmt.Errorf("parse session monitor model: %w", err)
		}
		live.monitor = r.newMonitor(live, reference)
	}
	r.mu.Lock()
	if existing := r.live[sessionID]; existing != nil {
		r.mu.Unlock()
		return existing, nil
	}
	r.live[sessionID] = live
	r.mu.Unlock()
	return live, nil
}

func (r *Runtime) judge() approval.Judge {
	if r.settings.JudgeModel == nil {
		return nil
	}
	return &approval.ModelJudge{Reference: *r.settings.JudgeModel, ClientFor: r.factory.Client}
}

func (r *Runtime) newAgent(live *liveSession) (*agent.Agent, error) {
	gate, err := approval.NewGate(approval.Mode(r.config.ApprovalMode), r.judge(), r)
	if err != nil {
		return nil, err
	}
	return agent.NewAgent(agent.Options{
		Sessions:     r.sessions,
		Snapshots:    r.snapshots,
		Tools:        r.toolbox,
		ClientFor:    r.factory.Client,
		Approval:     gate,
		Sink:         &hubSink{runtime: r, live: live},
		SystemPrompt: r.systemPrompt(live.session),
		Steer: func(*agent.Session) []model.Message {
			live.mu.Lock()
			defer live.mu.Unlock()
			texts := live.steer
			live.steer = nil
			messages := make([]model.Message, 0, len(texts))
			for _, text := range texts {
				messages = append(messages, model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}})
			}
			return messages
		},
	})
}

func (r *Runtime) projectSkills(cwd string) []skills.Skill {
	projectSkills := skills.LoadDir(filepath.Join(cwd, ".agents", "skills"), "project")
	hubSkills := skills.LoadDir(filepath.Join(r.config.StateDir, "skills"), "hub")
	return skills.Merge(hubSkills, projectSkills)
}

func (r *Runtime) systemPrompt(session *agent.Session) func(*agent.Session) (string, error) {
	return func(*agent.Session) (string, error) {
		parts := []string{
			"You are PiNest's coding agent. Work in the current workspace and use the available tools to complete the user's request.",
			"Tools: read files with read before writing or editing existing files; use write only for new files or complete rewrites; use edit for targeted exact replacements. Use the shell tool for listing, searching, and running commands.",
			"Treat tool errors as guidance: read the message and correct your action instead of assuming success.",
		}
		for _, agentFile := range findAgentFiles(session.Cwd) {
			if data, err := os.ReadFile(agentFile); err == nil {
				parts = append(parts, "# AGENTS.md instructions\n"+string(data))
			}
		}
		if section := skills.AvailableSection(r.projectSkills(session.Cwd)); section != "" {
			parts = append(parts, "You can read a skill's SKILL.md when its description is relevant.\n"+section)
		}
		return strings.Join(parts, "\n\n"), nil
	}
}

func findAgentFiles(cwd string) []string {
	dir, err := filepath.Abs(cwd)
	if err != nil {
		return nil
	}
	found := make([]string, 0)
	for {
		candidate := filepath.Join(dir, "AGENTS.md")
		if _, err := os.Stat(candidate); err == nil {
			found = append(found, candidate)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Nearest file last: read from the root towards the project.
	for i, j := 0, len(found)-1; i < j; i, j = i+1, j-1 {
		found[i], found[j] = found[j], found[i]
	}
	return found
}

func (r *Runtime) setNodeConfig(modelRef string, thinkingLevel string) error {
	reference, err := model.ParseReference(modelRef)
	if err != nil {
		return err
	}
	if _, err := r.registry.Resolve(reference); err != nil {
		return err
	}
	if _, err := r.factory.Client(context.Background(), reference); err != nil {
		return err
	}
	if thinkingLevel != "" {
		if !validThinkingLevel(thinkingLevel) {
			return fmt.Errorf("unsupported thinking level %q", thinkingLevel)
		}
		r.nodeCfg.ThinkingLevel = thinkingLevel
	}
	r.nodeCfg.DefaultModel = reference.ProtocolString()
	return r.saveNodeSettings()
}

func validThinkingLevel(value string) bool {
	switch value {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func (r *Runtime) nodeModels() (map[string]any, error) {
	models := make([]map[string]any, 0)
	providers := make([]map[string]any, 0)
	seenProviders := map[string]bool{}
	addProvider := func(provider string, configured bool, name string) {
		if seenProviders[provider] {
			return
		}
		seenProviders[provider] = true
		providers = append(providers, map[string]any{
			"id":            provider,
			"name":          name,
			"auth":          map[string]any{"configured": configured, "source": nil},
			"login_methods": []string{"api_key"},
		})
	}
	directProviders := []string{model.ProviderOpenAI, model.ProviderAnthropic, model.ProviderGoogle, model.ProviderOpenRouter, model.ProviderOpenAICompatible, model.ProviderOpenCodeGo, model.ProviderFireworks}
	displayNames := map[string]string{
		model.ProviderOpenAI: "OpenAI", model.ProviderAnthropic: "Anthropic", model.ProviderGoogle: "Google Gemini",
		model.ProviderOpenRouter: "OpenRouter", model.ProviderOpenAICompatible: "OpenAI-compatible", model.ProviderOpenCodeGo: "OpenCode Go", model.ProviderFireworks: "Fireworks",
	}
	for _, provider := range directProviders {
		credential := r.settings.Providers[provider]
		configured := credential.APIKey != "" || (provider == model.ProviderOpenAICompatible && credential.BaseURL != "")
		addProvider("direct:"+provider, configured, displayNames[provider])
		if !configured {
			continue
		}
		models = append(models, r.catalogModels(provider)...)
	}
	for _, manual := range r.settings.ManualModels {
		if manual.Backend != model.BackendDirect {
			continue
		}
		models = append(models, r.modelEntry(model.Reference{Backend: manual.Backend, Provider: manual.Provider, Model: manual.Model}, model.ModelInfo{
			ID: manual.Model, Name: manual.Name, Capabilities: manual.Capabilities,
		}, true))
	}
	sidecarModels := r.sidecarModelEntries()
	if len(sidecarModels) > 0 {
		addProvider("sidecar:cliproxyapi", true, "CLIProxyAPI")
		models = append(models, sidecarModels...)
	}

	defaults := map[string]any{"provider": nil, "model": nil, "thinking_level": r.nodeCfg.ThinkingLevel}
	if r.nodeCfg.DefaultModel != "" {
		if reference, err := model.ParseReference(r.nodeCfg.DefaultModel); err == nil {
			defaults["provider"] = string(reference.Backend) + ":" + reference.Provider
			defaults["model"] = reference.Model
		}
	}
	return map[string]any{"models": models, "providers": providers, "defaults": defaults}, nil
}

func (r *Runtime) catalogModels(provider string) []map[string]any {
	if r.registry == nil {
		return nil
	}
	catalogProviderID, ok := model.CatalogProviderID(provider)
	if !ok {
		return nil
	}
	result := make([]map[string]any, 0)
	for _, info := range r.registry.ModelsFor(catalogProviderID) {
		result = append(result, r.modelEntry(model.Reference{Backend: model.BackendDirect, Provider: provider, Model: info.ID}, info, true))
	}
	return result
}

func (r *Runtime) modelEntry(reference model.Reference, info model.ModelInfo, configured bool) map[string]any {
	levels := []string{"off"}
	if info.Capabilities.Thinking {
		levels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	}
	return map[string]any{
		"provider":        string(reference.Backend) + ":" + reference.Provider,
		"id":              reference.Model,
		"name":            info.Name,
		"reasoning":       info.Capabilities.Thinking,
		"thinking_levels": levels,
		"auth":            map[string]any{"configured": configured, "source": nil},
	}
}

func (r *Runtime) configOptions(session *agent.Session) []map[string]any {
	modelOptions := make([]map[string]any, 0)
	for _, provider := range []string{model.ProviderOpenAI, model.ProviderAnthropic, model.ProviderGoogle, model.ProviderOpenRouter, model.ProviderOpenAICompatible, model.ProviderOpenCodeGo, model.ProviderFireworks} {
		credential := r.settings.Providers[provider]
		if credential.APIKey == "" && !(provider == model.ProviderOpenAICompatible && credential.BaseURL != "") {
			continue
		}
		for _, entry := range r.catalogModels(provider) {
			modelOptions = append(modelOptions, map[string]any{
				"value": fmt.Sprintf("direct:%s/%v", provider, entry["id"]),
				"name":  entry["name"],
				"group": provider,
			})
		}
	}
	for _, manual := range r.settings.ManualModels {
		if manual.Backend != model.BackendDirect {
			continue
		}
		modelOptions = append(modelOptions, map[string]any{
			"value": fmt.Sprintf("direct:%s/%s", manual.Provider, manual.Model),
			"name":  manual.Name,
			"group": manual.Provider,
		})
	}
	for _, entry := range r.sidecarModelEntries() {
		provider, _ := entry["provider"].(string)
		modelOptions = append(modelOptions, map[string]any{
			"value": fmt.Sprintf("%s/%v", provider, entry["id"]),
			"name":  entry["name"],
			"group": provider,
		})
	}
	thinkingOptions := []map[string]any{
		{"value": "off", "name": "Off"}, {"value": "minimal", "name": "Minimal"}, {"value": "low", "name": "Low"},
		{"value": "medium", "name": "Medium"}, {"value": "high", "name": "High"}, {"value": "xhigh", "name": "XHigh"}, {"value": "max", "name": "Max"},
	}
	thinking := session.ThinkingLevel
	if thinking == "" {
		thinking = r.nodeCfg.ThinkingLevel
	}
	return []map[string]any{
		{"id": "model", "category": "model", "name": "Model", "current_value": session.Model.ProtocolString(), "options": modelOptions},
		{"id": "thought_level", "category": "thought_level", "name": "Thinking", "current_value": thinking, "options": thinkingOptions},
	}
}

func (r *Runtime) commands(session *agent.Session) []skills.Command {
	return skills.Commands(r.projectSkills(session.Cwd))
}

// sidecarModelEntries lists models the running CLIProxyAPI exposes. They are
// always sidecar-backed references so a sidecar outage cannot silently use a
// direct API key with the same provider name.
func (r *Runtime) sidecarModelEntries() []map[string]any {
	if r.sidecarProcess == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, err := r.sidecarProcess.ListModels(ctx)
	if err != nil {
		r.logger(fmt.Sprintf("[node] list sidecar models: %v", err))
		return nil
	}
	result := make([]map[string]any, 0, len(models))
	for _, item := range models {
		provider := item.OwnedBy
		if provider == "" {
			provider = "cliproxyapi"
		}
		reference := model.Reference{Backend: model.BackendSidecar, Provider: provider, Model: item.ID}
		result = append(result, r.modelEntry(reference, model.ModelInfo{
			ID: item.ID, Name: item.ID,
			Capabilities: model.Capabilities{Tools: true},
		}, true))
	}
	return result
}

func (r *Runtime) notify(method string, params any) {
	if r.transport != nil {
		_ = r.transport.Notify(method, params)
	}
}
