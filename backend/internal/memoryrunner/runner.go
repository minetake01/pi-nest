// Package memoryrunner curates memory inside the Hub: it hands what people
// said since the last run to an agent that has only memory and session tools.
package memoryrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/harness"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

const (
	cursorName = "memory/global"
	// batchSize is how many messages one run reviews; the rest waits for the next.
	batchSize = 120
)

type Settings struct {
	Enabled      bool   `json:"enabled"`
	Model        string `json:"model"`
	IntervalMS   int64  `json:"interval_ms"`
	OnlyWhenIdle bool   `json:"only_when_idle"`
}

type Status struct {
	Settings
	Running bool `json:"running"`
	// FinishedRuns counts since the Hub started. A run can begin and end
	// between two looks at Running.
	FinishedRuns int `json:"finished_runs"`
	// LastError explains why the last attempt did not even become a run.
	LastError string `json:"last_error"`
}

// Hub is what the runner's tools work on.
type Hub interface {
	harness.Caller
	RunnerTool(ctx context.Context, runID, name string, args map[string]any) (json.RawMessage, error)
}

type Config struct {
	// Dir holds the settings and the runner's own sessions.
	Dir    string
	DB     *hubdb.DB
	Models *modelhost.Host
	// Idle reports whether no session has a turn running.
	Idle   func() bool
	Logger func(string)
}

type Runner struct {
	config    Config
	sessions  *agent.SessionStore
	snapshots *snapshot.Store
	wake      chan struct{}

	mu        sync.Mutex
	settings  Settings
	running   bool
	finished  int
	stop      context.CancelFunc
	lastError string
}

func New(config Config) (*Runner, error) {
	runner := &Runner{
		config: config, wake: make(chan struct{}, 1),
		settings: Settings{IntervalMS: (5 * time.Minute).Milliseconds(), OnlyWhenIdle: true},
	}
	raw, err := os.ReadFile(runner.settingsPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read Memory Runner settings: %w", err)
	}
	if err == nil {
		if err := json.Unmarshal(raw, &runner.settings); err != nil {
			return nil, fmt.Errorf("parse Memory Runner settings: %w", err)
		}
	}
	if runner.sessions, err = agent.OpenSessionStore(filepath.Join(config.Dir, "sessions")); err != nil {
		return nil, err
	}
	runner.snapshots, err = snapshot.Open(filepath.Join(config.Dir, "snapshots"))
	return runner, err
}

func (r *Runner) settingsPath() string { return filepath.Join(r.config.Dir, "settings.json") }

func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Status{Settings: r.settings, Running: r.running, FinishedRuns: r.finished, LastError: r.lastError}
}

// Configure saves the settings before they take effect. Turning the runner on
// starts a run at once; turning it off stops the one in progress.
func (r *Runner) Configure(settings Settings) error {
	if settings.IntervalMS < time.Second.Milliseconds() {
		return domain.Invalid("interval_ms", "must be at least 1000")
	}
	if settings.Enabled {
		if _, err := r.config.Models.Usable(settings.Model); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	temp := r.settingsPath() + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temp, r.settingsPath()); err != nil {
		return err
	}
	r.settings, r.lastError = settings, ""
	if !settings.Enabled && r.stop != nil {
		r.stop()
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
	return nil
}

// Run works until ctx ends.
func (r *Runner) Run(ctx context.Context, hub Hub) {
	for {
		settings := r.Status().Settings
		var next <-chan time.Time
		if settings.Enabled {
			err := r.RunOnce(ctx, hub)
			if err != nil {
				r.config.Logger(fmt.Sprintf("[memory-runner] %v", err))
			}
			r.mu.Lock()
			r.lastError = ""
			if err != nil {
				r.lastError = err.Error()
			}
			r.mu.Unlock()
			timer := time.NewTimer(time.Duration(settings.IntervalMS) * time.Millisecond)
			defer timer.Stop()
			next = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-next:
		}
	}
}

// RunOnce reviews the next batch of messages. The cursor advances only after
// the agent finished, so a failed or stopped run is repeated.
func (r *Runner) RunOnce(ctx context.Context, hub Hub) error {
	settings := r.Status().Settings
	if settings.OnlyWhenIdle && !r.config.Idle() {
		return nil
	}
	cursor, err := r.config.DB.Cursor(ctx, cursorName)
	if err != nil {
		return err
	}
	after := int64(0)
	var expected *string
	if cursor != nil {
		after, expected = cursor.Seq, &cursor.LastProcessedEventID
	}
	events, err := r.config.DB.ReadEvents(ctx, hubdb.EventQuery{AfterSeq: &after, Kinds: []string{"user_message"}, Limit: batchSize})
	if err != nil || len(events) == 0 {
		return err
	}
	reference, err := r.config.Models.Usable(settings.Model)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.running, r.stop = true, cancel
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running, r.stop = false, nil
		r.finished++
		r.mu.Unlock()
	}()

	first, last := events[0], events[len(events)-1]
	sessions := map[string]bool{}
	for _, event := range events {
		sessions[event.SessionID] = true
	}
	run := domain.MemoryRun{
		// The time keeps a repeated range apart from the attempt that failed.
		RunID:   fmt.Sprintf("memory-%d-%d-%d", first.Seq, last.Seq, time.Now().UnixMilli()),
		Status:  "completed",
		FromSeq: first.Seq, ToSeq: last.Seq, FromEventID: first.EventID, FromSessionID: first.SessionID, ToEventID: last.EventID,
		EventCount: len(events), SessionCount: len(sessions), StartedAt: domain.Now(),
	}
	used := &usage{tools: map[string]int{}}
	stop, err := r.curate(ctx, hub, run.RunID, reference, events, used)
	if err == nil && stop == model.StopCancelled {
		return nil
	}
	if err == nil {
		_, err = r.config.DB.SetCursor(ctx, cursorName, last.EventID, expected)
	}
	run.FinishedAt = domain.Now()
	run.Turn = &domain.MemoryRunTurn{Model: reference.ProtocolString(), TotalTokens: used.tokens, Tools: used.tools}
	if err != nil {
		run.Status, run.Error = "failed", err.Error()
	}
	if recordErr := r.config.DB.AppendMemoryRun(ctx, run); recordErr != nil {
		return recordErr
	}
	r.config.Logger(fmt.Sprintf("[memory-runner] %s %s: %d messages", run.RunID, run.Status, len(events)))
	return nil
}

func (r *Runner) curate(ctx context.Context, hub Hub, runID string, reference model.Reference, events []domain.Event, used *usage) (model.StopReason, error) {
	registry := tools.NewRegistry(harness.NewTools(hub)...)
	for _, definition := range definitions {
		registry.Register(&runnerTool{hub: hub, runID: runID, definition: definition})
	}
	curator, err := agent.NewAgent(agent.Options{
		Sessions:  r.sessions,
		Snapshots: r.snapshots,
		Tools:     registry,
		ClientFor: r.config.Models.Client,
		Limits:    r.config.Models.Limits,
		Approval:  rejectAll{},
		Sink:      used,
		SystemPrompt: func(*agent.Session) (string, error) {
			return "You are PiNest Memory Runner. Use the provided memory tools to curate durable memory.", nil
		},
	})
	if err != nil {
		return "", err
	}
	session := agent.NewSession(runID, "hub", r.config.Dir, nil, reference)
	session.ThinkingLevel = "off"
	return curator.RunTurn(ctx, session, model.Message{
		Role:    model.RoleUser,
		Content: []model.Content{model.TextContent(BuildPrompt(runID, events))},
	})
}

// rejectAll covers a tool that would need a person: the runner has none.
type rejectAll struct{}

func (rejectAll) Authorize(context.Context, approval.Request) (approval.Result, error) {
	return approval.Result{Decision: approval.DecisionRejectOnce, DecidedBy: "gate", Reason: "Memory Runner has no local side-effect tools"}, nil
}

type usage struct {
	tokens int
	tools  map[string]int
}

func (u *usage) Record(_ context.Context, _ *agent.Session, event agent.Event) error {
	if event.Kind == agent.EventToolCall {
		u.tools[event.ToolName]++
	}
	if event.Kind == agent.EventTurnUsage && event.Usage != nil {
		u.tokens += event.Usage.TotalTokens
	}
	return nil
}

func (u *usage) Stream(context.Context, *agent.Session, agent.StreamNotification) error { return nil }

// BuildPrompt carries the messages complete and unmodified: a memory quotes
// its source word for word.
func BuildPrompt(runID string, events []domain.Event) string {
	digest := make([]string, 0, len(events))
	for _, event := range events {
		project := "null"
		if event.Meta.ProjectID != nil {
			project = *event.Meta.ProjectID
		}
		digest = append(digest, fmt.Sprintf(
			"### user_message [event_id=%s seq=%d ts=%s session_id=%s project_id=%s]\n%s",
			event.EventID, event.Seq, event.Ts, event.SessionID, project, event.Text(),
		))
	}
	return strings.Join([]string{
		fmt.Sprintf("You are PiNest Memory Runner (run_id: %s).", runID),
		"Review the unprocessed user messages below and update PiNest Memory via the memory tools (`memory_search`, `memory_get`, `memory_apply_patch`).",
		"",
		"Context rules:",
		"- The messages below are the complete, unmodified text of `user_message` events across every project. No assistant, tool, permission, or session events are included.",
		"- Session context is fetched on demand with `session_list`, `session_search`, `session_read`, `session_context`, `event_get`, and `events_after`.",
		"- If a message is short, ambiguous, refers to earlier work, or depends on what the assistant did, read the surrounding session before deciding. Do not fill gaps by assumption.",
		"- `session_read`, `session_search`, and `session_context` cap event text at 2000 characters; use `event_get` for one event's complete payload and text before citing it.",
		"",
		"Strict curation rules:",
		"1. Store ONLY durable higher-level user intent, standing preferences, environment/infra capabilities (SSH, tools, host paths), and project-specific invariants or pitfalls.",
		"2. Do NOT store transient implementation logs, test run counts, commit hashes, or intermediate debugging play-by-play.",
		"3. Choose the scope by reach: `global` for durable knowledge that is not specific to one project, `project:<id>` for knowledge specific to that project. Keep the two scopes strictly separated.",
		"4. Every `put` MUST cite exact `event_id`, `stated_at` (= event `ts`), and verbatim `quote` substring from the source event.",
		fmt.Sprintf("5. Use a `patch_id` prefixed with `%s:` for idempotency. If nothing durable changed, make no patch.", runID),
		"",
		"Unprocessed user messages:",
		strings.Join(digest, "\n\n"),
	}, "\n")
}
