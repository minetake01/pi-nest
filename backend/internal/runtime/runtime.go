package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/conn"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/epoch"
	"github.com/minetake01/pi-nest/backend/internal/harness"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/jobs"
	"github.com/minetake01/pi-nest/backend/internal/liveoutput"
	"github.com/minetake01/pi-nest/backend/internal/mcptools"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/project"
	"github.com/minetake01/pi-nest/backend/internal/prompt"
	"github.com/minetake01/pi-nest/backend/internal/record"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
	"github.com/minetake01/pi-nest/backend/internal/serve"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
	"github.com/minetake01/pi-nest/backend/internal/shell"
	"github.com/minetake01/pi-nest/backend/internal/skills"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/spill"
	"github.com/minetake01/pi-nest/backend/internal/tools"
	"github.com/minetake01/pi-nest/backend/internal/transport"
	"github.com/minetake01/pi-nest/backend/internal/trust"
	"github.com/minetake01/pi-nest/backend/internal/voice"
)

type liveSession struct {
	// session belongs to the turn while one runs.
	session *agent.Session
	// seen is a copy for others to read meanwhile, as of the last event. It
	// shares the messages, which only grow.
	seen     agent.Session
	recorder *recorder
	mu       sync.Mutex
	running  bool
	cancel   context.CancelFunc
	steer    []string
	// supplements are the monitor's notes and the skill a command loaded. They
	// ride along with the next step but never cause one.
	supplements []agent.Supplement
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
	monitor *sessionmonitor.Monitor
	// delivered are the memories the Session Monitor has already given this
	// session, in this turn or an earlier one.
	delivered map[string]bool
}

type Runtime struct {
	config     config.Config
	logger     func(string)
	client     *hubclient.Client
	transport  *transport.Transport
	key        *trust.Key
	devices    *trust.Store
	inbox      *trust.Inbox
	failed     chan error
	sessions   *agent.SessionStore
	snapshots  *snapshot.Store
	spills     *spill.Store
	background *jobs.Registry
	// tellingJobs keeps an older list of them from being told after a newer one.
	tellingJobs sync.Mutex
	output      *liveoutput.Board
	models      *modelhost.Host
	voice       *voice.Local
	toolbox     *tools.Registry
	projects    *project.Resolver

	mu         sync.Mutex
	live       map[string]*liveSession
	nodeCfg    nodeSettings
	pending    map[string]pendingPermission
	settingsMu sync.Mutex
	// definitions keeps one installation of them from meeting another.
	definitions sync.Mutex
	mcp         *mcptools.Servers

	// The node's own record of its sessions, and what brings it to the Hub.
	record   *record.Record
	sockets  *serve.Sockets
	recordDB *recorddb.DB
	server   *http.Server
	// listener is nil when other PCs cannot connect directly.
	ownListener, listener net.Listener
	tunnels               *tunnelListener
	// Each signal wakes one of the loops that startSync begins.
	registered, hubChanged, statusChanged, importDue chan struct{}

	stopSync context.CancelFunc
	syncing  sync.WaitGroup
	turns    sync.WaitGroup
	// exchanging keeps what a person set on a session from passing in both
	// directions at once.
	exchanging sync.Mutex
	importing  sync.Mutex
	hubProblem string
	readyEpoch uint64
}

func New(cfg config.Config, logger func(string)) *Runtime {
	if logger == nil {
		logger = func(string) {}
	}
	signal := func() chan struct{} { return make(chan struct{}, 1) }
	return &Runtime{
		config: cfg, logger: logger, live: map[string]*liveSession{}, pending: map[string]pendingPermission{}, failed: make(chan error, 1),
		registered: signal(), hubChanged: signal(), statusChanged: signal(), importDue: signal(),
	}
}

// Failed delivers the reason for which the node cannot go on.
func (r *Runtime) Failed() <-chan error { return r.failed }

func (r *Runtime) NodeID() string { return r.config.NodeID }

// Start serves GUIs before it looks for the Hub, and goes on without one.
func (r *Runtime) Start(ctx context.Context) error {
	if err := r.openTrust(); err != nil {
		return err
	}
	epochs, err := epoch.Open(r.config.StateDir)
	if err != nil {
		return err
	}
	if r.client, err = hubclient.Dial(r.key, r.config.HubURL, r.devices.Registry().Hub()); err != nil {
		return err
	}

	r.snapshots, err = snapshot.Open(filepath.Join(r.config.StateDir, "snapshots"))
	if err != nil {
		return err
	}
	if err := r.openRecord(ctx); err != nil {
		return err
	}
	if err := r.openJobs(); err != nil {
		return err
	}
	r.sessions, err = agent.OpenSessionStore(filepath.Join(r.config.StateDir, "sessions"), r.snapshots)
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

	shellName := shell.For(r.config.HostOS)
	shell, err := tools.NewShellTool(shellName)
	if err != nil {
		return err
	}
	r.toolbox = tools.NewRegistry(tools.ReadTool{}, tools.WriteTool{}, tools.EditTool{}, shell, tools.JobsTool{})
	for _, tool := range harness.NewTools(r) {
		r.toolbox.Register(tool)
	}
	r.projects = project.NewResolver(projectDirectory{r}, filepath.Join(r.config.StateDir, "projects.json"))
	if err := r.loadNodeSettings(); err != nil {
		return err
	}
	r.mcp = mcptools.NewServers(r.config.StateDir, r.toolbox, r.logger)
	r.mcp.Follow(ctx)

	tr, err := transport.New(transport.Options{
		Dial:           r.dial,
		NodeID:         r.config.NodeID,
		NextEpoch:      epochs.Next,
		Status:         r.nodeStatus,
		OnRegistered:   func() { raise(r.registered) },
		OnNotification: r.handleNotification,
		Logger:         r.logger,
	})
	if err != nil {
		return err
	}
	r.transport = tr
	if err := r.listen(); err != nil {
		return err
	}
	if err := r.publishStatus(); err != nil {
		return err
	}
	if err := r.serve(); err != nil {
		return err
	}
	r.startSync()
	return r.meetHub(ctx)
}

// meetHub connects to the Hub, or leaves that to the background. Only a Hub that
// no longer knows this node ends it.
func (r *Runtime) meetHub(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := r.syncDevices(ctx)
	var refused *conn.Error
	if errors.As(err, &refused) && refused.Status == http.StatusUnauthorized {
		return errRevoked
	}
	if err == nil {
		r.installDefinitions(ctx)
		err = r.transport.Start(ctx)
	}
	if err != nil {
		r.logger(fmt.Sprintf("[node] working without the Hub: %v", err))
		r.transport.Retry()
	}
	return nil
}

// installDefinitions installs the definitions once more at the start, which
// repairs what is missing. The MCP servers go on if they are the same.
func (r *Runtime) installDefinitions(ctx context.Context) {
	r.definitions.Lock()
	defer r.definitions.Unlock()
	if r.syncDefinitions(ctx, true) {
		r.mcp.Follow(ctx)
	}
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
	ended := make(chan struct{})
	go func() { r.turns.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
	}
	if r.mcp != nil {
		r.mcp.Close()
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
	if r.stopSync != nil {
		r.stopSync()
	}
	r.syncing.Wait()
	r.closeRecord()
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
	case "projects.changed", "sessions.changed":
		raise(r.hubChanged)
	case "tunnel.open":
		r.openTunnel(raw)
	}
}

// catchUp follows every connection to the Hub.
func (r *Runtime) catchUp(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := r.syncDevices(ctx); err != nil {
		r.logger(fmt.Sprintf("[node] device log: %v", err))
	}
	r.announce("")
	if err := r.recordDB.RetryRefused(ctx); err != nil {
		r.logger(fmt.Sprintf("[sync] %v", err))
	}
	raise(r.hubChanged)
	raise(r.importDue)
	r.refreshDefinitions()
}

func (r *Runtime) refreshDefinitions() {
	r.definitions.Lock()
	defer r.definitions.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if r.syncDefinitions(ctx, false) {
		r.mcp.Restart(ctx)
	}
}

func (r *Runtime) nodeStatus(context.Context) (domain.NodeStatus, error) {
	status := domain.NodeStatus{NodeID: r.config.NodeID, HostOS: r.config.HostOS, Projects: []domain.NodeProject{}, Addresses: r.addresses()}
	if r.inbox != nil {
		status.Run = r.inbox.Run()
	}
	entries, err := r.projects.Known()
	for _, entry := range entries {
		status.Projects = append(status.Projects, domain.NodeProject{ProjectID: entry.ProjectID, LocalPath: &entry.LocalPath})
	}
	return status, err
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
		return nil, fmt.Errorf("セッション %s を読めません: %w", sessionID, err)
	}
	git := project.InspectGit(session.Cwd)
	recorder := &recorder{log: r.record, sessionID: session.SessionID, meta: domain.EventMeta{
		NodeID: r.config.NodeID, HostOS: r.config.HostOS, ProjectID: session.ProjectID, GitHead: git.Head,
	}}
	live = &liveSession{session: session, recorder: recorder, delivered: r.deliveredMemories(sessionID)}
	r.mu.Lock()
	if existing := r.live[sessionID]; existing != nil {
		r.mu.Unlock()
		return existing, nil
	}
	r.live[sessionID] = live
	r.mu.Unlock()
	return live, nil
}

func (r *Runtime) judge(sessionID string) approval.Judge {
	reference, err := model.ParseReference(r.nodeConfig().JudgeModel)
	if err != nil {
		// None is chosen.
		return nil
	}
	return &approval.ModelJudge{Choose: func(ctx context.Context, question model.DecisionQuestion) (model.DecisionAnswer, error) {
		answer, call, err := r.models.Choose(ctx, reference, question)
		if live, err := r.liveSession(sessionID); err == nil {
			r.recordSide(live, domain.SideApproval, call)
		}
		if err != nil {
			r.logger(fmt.Sprintf("[approval] %s: %v", reference.String(), err))
		}
		return answer, err
	}}
}

func (r *Runtime) newAgent(live *liveSession) (*agent.Agent, error) {
	return agent.NewAgent(agent.Options{
		Sessions:  r.sessions,
		Snapshots: r.snapshots,
		Tools:     r.toolbox,
		ClientFor: r.models.Client,
		Limits:    r.models.Limits,
		Price:     r.models.Price,
		Approval:  r,
		Spills:    r.spills,
		Jobs:      r.background,
		Output:    r.output,
		Sink:      &recordSink{runtime: r, live: live},
		SystemPrompt: func(session *agent.Session) (string, error) {
			return prompt.System(r.place(session)), nil
		},
		Supplements: func(*agent.Session) []agent.Supplement { return live.takeSupplements() },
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
			live.steerable = len(live.steer) > 0 || live.newsToAnswer()
			return live.steerable
		},
	})
}

func (r *Runtime) place(session *agent.Session) prompt.Place {
	return prompt.Place{Model: session.Model.Model, Cwd: session.Cwd, HostOS: r.config.HostOS, Skills: r.skillsIn(session.Cwd)}
}

func (r *Runtime) skillsIn(cwd string) []skills.Skill {
	return skills.For(filepath.Join(r.config.StateDir, "skills"), cwd)
}

func (r *Runtime) nodeModels() map[string]any {
	nodeCfg := r.nodeConfig()
	defaults := map[string]any{"provider": nil, "model": nil, "thinking_level": nodeCfg.ThinkingLevel}
	if nodeCfg.DefaultModel != "" {
		if reference, err := model.ParseReference(nodeCfg.DefaultModel); err == nil {
			defaults["provider"] = reference.Connection()
			defaults["model"] = reference.Model
		}
	}
	return map[string]any{"models": r.models.Models(), "connections": r.models.Connections(false), "defaults": defaults}
}

// runConfig is what the next turn of a session runs with.
type runConfig struct {
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinking_level"`
}

func (r *Runtime) runConfig(session *agent.Session) runConfig {
	level := session.ThinkingLevel
	if level == "" {
		level = r.nodeConfig().ThinkingLevel
	}
	return runConfig{Model: session.Model.String(), ThinkingLevel: level}
}

// tellHub lets the Hub show the others what runs here.
func (r *Runtime) tellHub(method string, params any) {
	if r.online() {
		_ = r.transport.Notify(method, params)
	}
}
