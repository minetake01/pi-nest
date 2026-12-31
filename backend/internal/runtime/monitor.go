package runtime

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// startMonitor begins watching one turn, unless the monitor is off. The end of the
// turn closes it.
func (r *Runtime) startMonitor(live *liveSession, prompt string) error {
	settings := r.monitorConfig()
	if settings.Type == "" {
		return nil
	}
	reference, err := model.ParseReference(settings.Model)
	if err != nil {
		return fmt.Errorf("Session Monitor のモデル: %w", err)
	}
	session := live.session
	monitor := sessionmonitor.Watch(sessionmonitor.Options{
		Config: sessionmonitor.Config{
			Type: settings.Type, Model: reference, Interval: time.Duration(settings.IntervalMS) * time.Millisecond,
		},
		SessionID: session.SessionID,
		Prompt:    strings.TrimSpace(prompt),
		Ask: func(ctx context.Context, request model.Request) (*model.Response, error) {
			response, call, err := r.models.Ask(ctx, request)
			r.recordSide(live, domain.SideSessionMonitor, call)
			return response, err
		},
		Choose: func(ctx context.Context, reference model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, error) {
			answer, call, err := r.models.Choose(ctx, reference, question)
			r.recordSide(live, domain.SideSessionMonitor, call)
			return answer, err
		},
		QueryMemory: func(ctx context.Context, query string, limit int) ([]sessionmonitor.Candidate, error) {
			return r.queryMonitorMemory(ctx, session.SessionID, session.ProjectID, query, limit)
		},
		Delivered: func() map[string]bool {
			live.mu.Lock()
			defer live.mu.Unlock()
			return maps.Clone(live.delivered)
		},
		Deliver: func(delivery sessionmonitor.Delivery) bool { return r.deliverMonitorNote(live, delivery) },
		Logger:  r.logger,
	})
	live.mu.Lock()
	live.monitor = monitor
	live.mu.Unlock()
	return nil
}

// recordSide records a model call beside the conversation; call is nil when it
// failed.
func (r *Runtime) recordSide(live *liveSession, purpose string, call *model.Call) {
	if call == nil {
		return
	}
	payload := domain.SideUsagePayload{
		Purpose: purpose, Model: call.Model.String(), CostUSD: call.CostUSD, Account: call.Account,
		StartedAt: domain.Timestamp(call.StartedAt), DurationMS: call.Duration.Milliseconds(),
	}
	if usage := call.Usage; usage != nil {
		payload.InputTokens, payload.OutputTokens, payload.CacheReadTokens = &usage.InputTokens, &usage.OutputTokens, &usage.CacheReadTokens
	}
	if err := live.recorder.append(context.Background(), domain.ActorSystem, "side_usage", payload); err != nil {
		r.logger(fmt.Sprintf("[node] %v", err))
	}
}

// deliverMonitorNote records a note the Session Monitor wrote and offers it to
// the running turn. It says false when no turn is running or the note could not
// be kept.
func (r *Runtime) deliverMonitorNote(live *liveSession, delivery sessionmonitor.Delivery) bool {
	live.mu.Lock()
	defer live.mu.Unlock()
	if !live.running {
		return false
	}
	if err := live.recorder.append(context.Background(), domain.ActorMonitor, "session_monitor_note", domain.SessionMonitorNotePayload{
		Phase:      string(delivery.Phase),
		ModelType:  delivery.ModelType,
		Model:      delivery.Model,
		Content:    delivery.Content,
		UnitIDs:    delivery.UnitIDs,
		DurationMS: delivery.DurationMS,
	}); err != nil {
		r.logger(fmt.Sprintf("[session-monitor] record note: %v", err))
		return false
	}
	if live.delivered == nil {
		live.delivered = map[string]bool{}
	}
	for _, id := range delivery.UnitIDs {
		live.delivered[id] = true
	}
	live.supplements = append(live.supplements, agent.Supplement{Origin: model.OriginMemory, Text: notTheUser + delivery.Content})
	return true
}

// deliveredMemories reads which memories the Session Monitor has already given
// a session, from the notes in its record, so that a restarted node remembers.
func (r *Runtime) deliveredMemories(sessionID string) map[string]bool {
	delivered := map[string]bool{}
	if r.recordDB == nil {
		return delivered
	}
	events, err := r.recordDB.ReadEvents(context.Background(), recorddb.EventQuery{
		SessionID: &sessionID, Kinds: []string{"session_monitor_note"}, Limit: 5000,
	})
	if err != nil {
		r.logger(fmt.Sprintf("[session-monitor] read delivered memories: %v", err))
		return delivered
	}
	for _, event := range events {
		ids, _ := event.Payload["unit_ids"].([]any)
		for _, id := range ids {
			if id, ok := id.(string); ok {
				delivered[id] = true
			}
		}
	}
	return delivered
}

// queryMonitorMemory searches memory for a session's monitor. Memories written
// from that session's own messages are left out: it already knows them.
func (r *Runtime) queryMonitorMemory(ctx context.Context, sessionID string, projectID *string, query string, limit int) ([]sessionmonitor.Candidate, error) {
	if !r.online() {
		return nil, errHubAway
	}
	found, err := r.client.SearchMemory(ctx, sessionID, projectID, query, limit)
	if err != nil {
		return nil, err
	}
	candidates := make([]sessionmonitor.Candidate, 0, len(found))
	for _, memory := range found {
		candidates = append(candidates, sessionmonitor.Candidate{UnitID: memory.ID, StatedAt: memory.StatedAt, Content: memory.Content})
	}
	return candidates, nil
}

// observeMonitor shows the monitor the thinking and the tool calls of its turn. It
// does not get the results of tools.
func (live *liveSession) observeMonitor(event agent.Event) {
	live.mu.Lock()
	monitor := live.monitor
	live.mu.Unlock()
	if monitor == nil {
		return
	}
	switch event.Kind {
	case agent.EventThought:
		monitor.Thought(event.Text)
	case agent.EventToolCall:
		monitor.Used(sessionmonitor.ToolUse{Name: event.ToolName, Title: tools.Title(event.ToolInput), Input: string(event.ToolInput)})
	}
}
