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

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/harness"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/identity"
	"github.com/minetake01/pi-nest/backend/internal/jobs"
	"github.com/minetake01/pi-nest/backend/internal/mcptools"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/project"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
	"github.com/minetake01/pi-nest/backend/internal/skills"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/spill"
	"github.com/minetake01/pi-nest/backend/internal/tools"
	"github.com/minetake01/pi-nest/backend/internal/transport"
	"github.com/minetake01/pi-nest/backend/internal/trust"
	"github.com/minetake01/pi-nest/backend/internal/voice"
)

type liveSession struct {
	session  *agent.Session
	recorder *hubclient.Recorder
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	steer    []string
	// supplements are the monitor's notes and the skill a command loaded. They
	// ride along with the next step but never cause one.
	supplements []string
	steerable   bool
	// ended are the jobs whose end the model has not read of. They cause a step,
	// and a turn when none is running.
	ended []jobs.Ended
	// woken says that the running turn began with such an end, until the model
	// is told.
	woken bool
	// quiet says that the last turn was stopped or failed, so that nothing but
	// the user starts the next.
	quiet bool

	// The monitor lives for one turn, so a changed setting applies to the next.
	monitor        *sessionmonitor.Monitor
	monitorThought string
	monitorTools   []sessionmonitor.ToolUse
}

type Runtime struct {
	config     config.Config
	logger     func(string)
	client     *hubclient.Client
	transport  *transport.Transport
	identity   *identity.Store
	conn       *hubconn.Client
	key        *trust.Key
	devices    *trust.Store
	inbox      *trust.Inbox
	failed     chan error
	sessions   *agent.SessionStore
	snapshots  *snapshot.Store
	spills     *spill.Store
	background *jobs.Registry
	models     *modelhost.Host
	voice      *voice.Local
	toolbox    *tools.Registry
	projects   *project.Resolver

	mu           sync.Mutex
	live         map[string]*liveSession
	nodeCfg      nodeSettings
	pending      map[string]pendingPermission
	mcpConns     []*mcptools.Connection
	mcpToolNames []string
	mcpMu        sync.Mutex
	settingsMu   sync.Mutex
}

func New(cfg config.Config, logger func(string)) *Runtime {
	if logger == nil {
		logger = func(string) {}
	}
	return &Runtime{config: cfg, logger: logger, live: map[string]*liveSession{}, pending: map[string]pendingPermission{}, failed: make(chan error, 1)}
}

// Failed delivers the reason for which the node cannot go on.
func (r *Runtime) Failed() <-chan error { return r.failed }

func (r *Runtime) NodeID() string { return r.config.NodeID }

func (r *Runtime) Start(ctx context.Context) error {
	if err := r.openTrust(); err != nil {
		return err
	}
	store, err := identity.Open(r.config.StateDir)
	if err != nil {
		return err
	}
	r.identity = store
	if r.conn, err = hubconn.Dial(r.key, r.config.HubURL, r.devices.Registry().Hub()); err != nil {
		return err
	}
	if err := r.syncDevices(ctx); err != nil {
		return fmt.Errorf("Hub に接続できません: %w", err)
	}
	r.client = hubclient.NewClient(r.config.HubURL, r.conn.HTTP())

	r.snapshots, err = snapshot.Open(filepath.Join(r.config.StateDir, "snapshots"))
	if err != nil {
		return err
	}
	r.snapshots.SetUploader(func(ctx context.Context, digest snapshot.Digest, data []byte) error {
		return r.client.PutSnapshot(ctx, digest.String(), data)
	})
	r.spills, err = spill.Open(filepath.Join(r.config.StateDir, "spills"))
	if err != nil {
		return err
	}
	r.background = jobs.NewRegistry(r.spills)
	r.background.OnEnd = r.jobEnded
	r.sessions, err = agent.OpenSessionStore(filepath.Join(r.config.StateDir, "sessions"))
	if err != nil {
		return err
	}
	r.models, err = modelhost.Open(ctx, modelhost.Config{
		Dir: r.config.StateDir, SettingsPath: r.config.ModelSettingsPath,
		CatalogURL: r.config.ModelsDevURL, Logger: r.logger,
	})
	if err != nil {
		return err
	}

	r.openVoice()

	shellName := tools.ShellNameForOS(r.config.HostOS)
	shell, err := tools.NewShellTool(shellName)
	if err != nil {
		return err
	}
	r.toolbox = tools.NewRegistry(tools.ReadTool{}, tools.WriteTool{}, tools.EditTool{}, shell, tools.JobsTool{})
	for _, tool := range harness.NewTools(r.client) {
		r.toolbox.Register(tool)
	}
	r.projects = project.NewResolver(r.client, filepath.Join(r.config.StateDir, "projects.json"))
	if err := r.loadNodeSettings(); err != nil {
		return err
	}
	r.syncDefinitions(ctx, true)
	r.loadMCPServers(ctx)

	tr, err := transport.New(transport.Options{
		Dial:   r.dial,
		Run:    r.inbox.Run(),
		NodeID: r.config.NodeID,
		HostOS: r.config.HostOS,
		NextEpoch: func() (uint64, error) {
			return r.identity.NextEpoch()
		},
		GetProjects: r.knownProjects,
		GetConfig: func() transport.RuntimeConfig {
			return transport.RuntimeConfig{ApprovalMode: string(r.approvalMode())}
		},
		OnRequest:      r.handleHubRequest,
		OnRegistered:   r.catchUp,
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
	if r.background != nil {
		r.background.StopAll()
	}
	if r.models != nil {
		r.models.Close()
	}
	if r.voice != nil {
		r.voice.Close()
	}
	if r.transport != nil {
		r.transport.Stop()
	}
}

func (r *Runtime) handleNotification(method string, raw json.RawMessage) {
	switch method {
	case "devices.changed":
		var body struct {
			Log []trust.Signed `json:"log"`
		}
		err := json.Unmarshal(raw, &body)
		if err == nil {
			err = r.followDevices(body.Log)
		}
		if err != nil {
			r.logger(fmt.Sprintf("[node] device log refused: %v", err))
		}
	case "definitions.changed":
		r.refreshDefinitions()
	}
}

func (r *Runtime) catchUp() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := r.syncDevices(ctx); err != nil {
		r.logger(fmt.Sprintf("[node] device log: %v", err))
	}
	r.refreshDefinitions()
}

func (r *Runtime) refreshDefinitions() {
	r.mcpMu.Lock()
	defer r.mcpMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if r.syncDefinitions(ctx, false) {
		r.reloadMCPServers(ctx)
	}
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

// loadMCPServers connects the Hub-distributed MCP server definitions cached on
// this node. A server that fails to start is logged and skipped; it must not
// take the whole node down.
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
	entries, err := r.projects.Known()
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
	recorder := &hubclient.Recorder{
		Client:    r.client,
		SessionID: session.SessionID,
		NodeID:    r.config.NodeID,
		HostOS:    r.config.HostOS,
		ProjectID: session.ProjectID,
		GitHead:   git.Head,
	}
	live = &liveSession{session: session, recorder: recorder}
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
	settings := r.models.Settings()
	if settings.JudgeModel == nil {
		return nil
	}
	reference := *settings.JudgeModel
	return &approval.ModelJudge{Choose: func(ctx context.Context, question model.DecisionQuestion) (model.DecisionAnswer, error) {
		answer, err := r.models.Choose(ctx, reference, question)
		if err != nil {
			r.logger(fmt.Sprintf("[approval] %s: %v", reference.ProtocolString(), err))
		}
		return answer, err
	}}
}

func (r *Runtime) newAgent(live *liveSession) (*agent.Agent, error) {
	return agent.NewAgent(agent.Options{
		Sessions:     r.sessions,
		Snapshots:    r.snapshots,
		Tools:        r.toolbox,
		ClientFor:    r.models.Client,
		Limits:       r.models.Limits,
		Price:        r.models.Price,
		Approval:     r,
		Spills:       r.spills,
		Jobs:         r.background,
		Sink:         &hubSink{runtime: r, live: live},
		SystemPrompt: r.systemPrompt(live.session),
		Supplements:  func(*agent.Session) []string { return live.takeSupplements() },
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
		SteerPending: func() bool {
			live.mu.Lock()
			defer live.mu.Unlock()
			// Nothing waiting means the turn is ending: refuse later messages
			// rather than accept one nobody will read.
			live.steerable = len(live.steer) > 0 || len(live.news()) > 0
			return live.steerable
		},
	})
}

// projectSkills lists only the Hub's skills for an empty cwd: a session without
// a folder has no project layer.
func (r *Runtime) projectSkills(cwd string) []skills.Skill {
	hubSkills := skills.LoadDir(filepath.Join(r.config.StateDir, "skills"), "hub")
	if cwd == "" {
		return hubSkills
	}
	projectSkills := skills.LoadDir(filepath.Join(cwd, ".agents", "skills"), "project")
	return skills.Merge(hubSkills, projectSkills)
}

func (r *Runtime) systemPrompt(session *agent.Session) func(*agent.Session) (string, error) {
	return func(*agent.Session) (string, error) {
		parts := []string{
			"You are PiNest's coding agent. Complete the user's request with the available tools. When you change something, check that it works before you report it as done.",
			"Use the shell to list and search files, edit to change part of a file, and write for new files and complete rewrites.",
			"When a tool call fails, its result says why. Correct the cause before you try again, and do not report a failed step as done.",
			"To show the user an image file (PNG, JPEG, GIF, WebP, SVG), write it in your answer as Markdown: ![description](path). The path is absolute or relative to the working directory, uses forward slashes, and stands in <angle brackets> if it contains spaces. The file must exist when you answer. Images on the web appear only as links.",
			// What differs between sessions follows what does not, so that
			// providers can reuse the beginning.
			fmt.Sprintf("You are powered by the model %s.\nWorking directory: %s\nOperating system: %s", session.Model.Model, session.Cwd, r.config.HostOS),
		}
		instructions := make([]string, 0)
		for _, agentFile := range findAgentFiles(session.Cwd) {
			if data, err := os.ReadFile(agentFile); err == nil {
				// A tag, because the files have Markdown headings of their own.
				instructions = append(instructions, "<project_instructions path=\""+agentFile+"\">\n"+strings.TrimSpace(string(data))+"\n</project_instructions>")
			}
		}
		if len(instructions) > 0 {
			parts = append(parts, "Follow the AGENTS.md instructions below. Where they conflict, a later file overrides an earlier one, and what the user says in the conversation overrides them all.")
			parts = append(parts, instructions...)
		}
		if section := skills.AvailableSection(r.projectSkills(session.Cwd)); section != "" {
			parts = append(parts, "Skills are instructions for particular kinds of work. When a description below matches the task, read that SKILL.md before you start and follow it. Relative paths in it start from its own directory.\n"+section)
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

func validThinkingLevel(value string) bool {
	switch value {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func (r *Runtime) nodeModels() map[string]any {
	nodeCfg := r.nodeConfig()
	defaults := map[string]any{"provider": nil, "model": nil, "thinking_level": nodeCfg.ThinkingLevel}
	if nodeCfg.DefaultModel != "" {
		if reference, err := model.ParseReference(nodeCfg.DefaultModel); err == nil {
			defaults["provider"] = string(reference.Backend) + ":" + reference.Provider
			defaults["model"] = reference.Model
		}
	}
	return map[string]any{"models": r.models.Models(), "connections": r.models.Connections(false), "defaults": defaults}
}

func (r *Runtime) configOptions(session *agent.Session) []map[string]any {
	models := r.models.Models()
	modelOptions := make([]map[string]any, 0, len(models))
	for _, entry := range models {
		modelOptions = append(modelOptions, map[string]any{
			"value": entry.Provider + "/" + entry.ID,
			"name":  entry.Name,
			"group": entry.Provider,
		})
	}
	thinkingOptions := []map[string]any{
		{"value": "off", "name": "Off"}, {"value": "minimal", "name": "Minimal"}, {"value": "low", "name": "Low"},
		{"value": "medium", "name": "Medium"}, {"value": "high", "name": "High"}, {"value": "xhigh", "name": "XHigh"}, {"value": "max", "name": "Max"},
	}
	thinking := session.ThinkingLevel
	if thinking == "" {
		thinking = r.nodeConfig().ThinkingLevel
	}
	return []map[string]any{
		{"id": "model", "category": "model", "name": "Model", "current_value": session.Model.ProtocolString(), "options": modelOptions},
		{"id": "thought_level", "category": "thought_level", "name": "Thinking", "current_value": thinking, "options": thinkingOptions},
	}
}

func (r *Runtime) notify(method string, params any) {
	if r.transport != nil {
		_ = r.transport.Notify(method, params)
	}
}
