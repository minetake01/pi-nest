package memoryrunner

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/node-go/internal/agent"
	"github.com/minetake01/pi-nest/node-go/internal/approval"
	"github.com/minetake01/pi-nest/node-go/internal/harness"
	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/snapshot"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
)

const autoContextLimit = 120

type Config struct {
	HubURL            string
	MemoryToken       string
	Model             string
	CursorName        string
	Interval          time.Duration
	OnlyWhenIdle      bool
	WorkDir           string
	StateDir          string
	ModelSettingsPath string
}

type Result struct {
	Ran           bool
	SkippedReason string
	RunID         string
	EventCount    int
	Err           error
}

type Runner struct {
	cfg       Config
	client    *hub.Client
	factory   *model.Factory
	sessions  *agent.SessionStore
	snapshots *snapshot.Store
	logger    func(string)
	mu        sync.Mutex
	running   bool
}

func New(ctx context.Context, cfg Config, logger func(string)) (*Runner, error) {
	if logger == nil {
		logger = func(string) {}
	}
	if cfg.MemoryToken == "" {
		return nil, fmt.Errorf("PI_NEST_MEMORY_TOKEN is required")
	}
	if cfg.Model == "" {
		return nil, fmt.Errorf("PI_NEST_MEMORY_MODEL is required (backend:provider/model)")
	}
	settings, err := model.LoadSettings(cfg.ModelSettingsPath)
	if err != nil {
		return nil, err
	}
	catalog, err := model.LoadCatalogWithCache(ctx, cfg.StateDir+"/models.dev.json", model.ModelsDevURL, nil)
	if err != nil {
		logger(fmt.Sprintf("[memory-runner] models.dev catalog unavailable: %v", err))
		catalog = nil
	}
	registry, err := settings.BuildRegistry(catalog)
	if err != nil {
		return nil, err
	}
	reference, err := model.ParseReference(cfg.Model)
	if err != nil {
		return nil, err
	}
	if _, err := registry.Resolve(reference); err != nil {
		return nil, err
	}
	sessions, err := agent.OpenSessionStore(cfg.StateDir + "/sessions")
	if err != nil {
		return nil, err
	}
	snapshots, err := snapshot.Open(cfg.StateDir + "/snapshots")
	if err != nil {
		return nil, err
	}
	return &Runner{
		cfg:       cfg,
		client:    hub.NewClient(cfg.HubURL, cfg.MemoryToken, nil),
		factory:   model.NewFactory(model.FactoryConfig{Settings: settings}),
		sessions:  sessions,
		snapshots: snapshots,
		logger:    logger,
	}, nil
}

func (r *Runner) RunOnce(ctx context.Context) Result {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return Result{SkippedReason: "already_running"}
	}
	r.running = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	if r.cfg.OnlyWhenIdle {
		idle, err := r.client.HubIdle(ctx)
		if err != nil {
			return Result{Err: err}
		}
		if !idle {
			return Result{SkippedReason: "hub_busy"}
		}
	}
	cursor, err := r.client.GetCursor(ctx, r.cfg.CursorName)
	if err != nil {
		return Result{Err: err}
	}
	afterSeq := int64(0)
	var expectedEventID *string
	if cursor != nil {
		afterSeq = cursor.Seq
		value := cursor.LastProcessedEventID
		expectedEventID = &value
	}
	events, err := r.client.ReadEvents(ctx, afterSeq, []string{"user_message"}, autoContextLimit)
	if err != nil {
		return Result{Err: err}
	}
	if len(events) == 0 {
		return Result{SkippedReason: "no_new_events"}
	}
	first, last := events[0], events[len(events)-1]
	runID := fmt.Sprintf("memory-%d-%d", first.Seq, last.Seq)
	startedAt := time.Now().UTC().Format(time.RFC3339Nano)
	sessionCount := map[string]bool{}
	for _, event := range events {
		sessionCount[event.SessionID] = true
	}

	reference, err := model.ParseReference(r.cfg.Model)
	if err != nil {
		return Result{Ran: true, RunID: runID, EventCount: len(events), Err: err}
	}
	sink := &countingSink{}
	registry := tools.NewRegistry()
	for _, tool := range harness.NewTools(r.client) {
		registry.Register(tool)
	}
	for _, tool := range memoryTools(r.client, runID) {
		registry.Register(tool)
	}
	runnerAgent, err := agent.NewAgent(agent.Options{
		Sessions:  r.sessions,
		Snapshots: r.snapshots,
		Tools:     registry,
		ClientFor: r.factory.Client,
		Approval:  rejectAll{},
		Sink:      sink,
		SystemPrompt: func(*agent.Session) (string, error) {
			return "You are PiNest Memory Runner. Use the provided memory tools to curate durable memory. Do not modify files or run shell commands.", nil
		},
	})
	if err != nil {
		return Result{Ran: true, RunID: runID, EventCount: len(events), Err: err}
	}
	session := agent.NewSession(runID+"-"+fmt.Sprint(time.Now().UnixNano()), "memory-runner", r.cfg.WorkDir, nil, reference)
	session.ThinkingLevel = "off"
	prompt := BuildPrompt(runID, events)
	_, turnErr := runnerAgent.RunTurn(ctx, session, model.Message{
		Role:    model.RoleUser,
		Content: []model.Content{model.TextContent(prompt)},
	})

	if turnErr != nil {
		failed := map[string]any{
			"run_id": runID, "status": "failed",
			"from_seq": first.Seq, "to_seq": last.Seq,
			"from_event_id": first.EventID, "from_session_id": first.SessionID,
			"to_event_id": last.EventID,
			"event_count": len(events), "session_count": len(sessionCount),
			"started_at": startedAt, "finished_at": time.Now().UTC().Format(time.RFC3339Nano),
			"error": turnErr.Error(),
		}
		_ = r.client.AppendMemoryRun(ctx, failed)
		return Result{Ran: true, RunID: runID, EventCount: len(events), Err: turnErr}
	}
	if err := r.client.SetCursor(ctx, r.cfg.CursorName, last.EventID, expectedEventID); err != nil {
		return Result{Ran: true, RunID: runID, EventCount: len(events), Err: err}
	}
	completed := map[string]any{
		"run_id": runID, "status": "completed",
		"from_seq": first.Seq, "to_seq": last.Seq,
		"from_event_id": first.EventID, "from_session_id": first.SessionID,
		"to_event_id": last.EventID,
		"event_count": len(events), "session_count": len(sessionCount),
		"started_at": startedAt, "finished_at": time.Now().UTC().Format(time.RFC3339Nano),
		"turn": map[string]any{
			"model": r.cfg.Model, "total_tokens": sink.totalTokens, "tools": sink.tools,
		},
	}
	if err := r.client.AppendMemoryRun(ctx, completed); err != nil {
		return Result{Ran: true, RunID: runID, EventCount: len(events), Err: err}
	}
	return Result{Ran: true, RunID: runID, EventCount: len(events)}
}

// The memory runner has no local file or shell tools. Any tool that would
// still require human approval is rejected rather than waiting for a person.
type rejectAll struct{}

func (rejectAll) Authorize(context.Context, approval.Request) (approval.Result, error) {
	return approval.Result{Decision: approval.DecisionRejectOnce, DecidedBy: "gate", Reason: "Memory Runner has no local side-effect tools"}, nil
}

type countingSink struct {
	totalTokens int
	tools       map[string]int
}

func (s *countingSink) Record(_ context.Context, _ *agent.Session, event agent.Event) error {
	if event.Kind == agent.EventToolCall {
		if s.tools == nil {
			s.tools = map[string]int{}
		}
		s.tools[event.ToolName]++
	}
	if event.Kind == agent.EventTurnUsage && event.Usage != nil {
		s.totalTokens += event.Usage.TotalTokens
	}
	return nil
}

func (s *countingSink) Stream(context.Context, *agent.Session, agent.StreamNotification) error {
	return nil
}

// BuildPrompt formats the complete unmodified text of the unprocessed
// user_message events. Only user speech enters this automatic context.
func BuildPrompt(runID string, events []hub.EventEnvelope) string {
	digest := make([]string, 0, len(events))
	for _, event := range events {
		projectID := "null"
		if event.Meta.ProjectID != nil {
			projectID = *event.Meta.ProjectID
		}
		digest = append(digest, fmt.Sprintf(
			"### user_message [event_id=%s seq=%d ts=%s session_id=%s project_id=%s]\n%s",
			event.EventID, event.Seq, event.Ts, event.SessionID, projectID, event.Text(),
		))
	}
	return strings.Join([]string{
		fmt.Sprintf("You are PiNest Memory Runner (run_id: %s).", runID),
		"Review the unprocessed user messages below and update PiNest Memory via the memory tools (`memory_search`, `memory_get`, `memory_apply_patch`).",
		"",
		"Context rules:",
		"- The messages below are the complete, unmodified text of `user_message` events across every project. No assistant, tool, permission, or session events are included.",
		"- Session context is fetched on demand. The PiNest harness tools also expose `session_list`, `session_search`, `session_read`, `session_context`, `event_get`, and `events_after`.",
		"- If a message is short, ambiguous, refers to earlier work, or depends on what the assistant did, read the surrounding session before deciding. Do not fill gaps by assumption.",
		"- `session_read`, `session_search`, and `session_context` cap event text at 2000 characters; use `event_get` for one event's complete payload and text before citing it.",
		"",
		"Strict curation rules:",
		"1. Store ONLY durable higher-level user intent, standing preferences, environment/infra capabilities (SSH, tools, host paths), and project-specific invariants or pitfalls.",
		"2. Do NOT store transient implementation logs, test run counts, commit hashes, or intermediate debugging play-by-play.",
		"3. Choose the scope by reach: `global` for durable knowledge that is not specific to one project, `project:<id>` for knowledge specific to that project. Keep the two scopes strictly separated.",
		"4. Every `put` MUST cite exact `event_id`, `stated_at` (= event `ts`), and verbatim `quote` substring from the source event.",
		"5. Use `patch_id` prefixed with `${runId}:` for idempotency. If nothing durable changed, make no patch.",
		"",
		"Unprocessed user messages:",
		strings.Join(digest, "\n\n"),
	}, "\n")
}
