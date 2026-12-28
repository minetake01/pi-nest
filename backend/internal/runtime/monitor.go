package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// startMonitor begins watching one turn. It returns nil while the monitor is off.
func (r *Runtime) startMonitor(live *liveSession, prompt string) (*sessionmonitor.Monitor, error) {
	settings := r.monitorConfig()
	var monitor *sessionmonitor.Monitor
	if settings.Type != "" {
		reference, err := model.ParseReference(settings.Model)
		if err != nil {
			return nil, fmt.Errorf("parse session monitor model: %w", err)
		}
		monitor = r.newMonitor(live, sessionmonitor.Config{
			Type:     settings.Type,
			Model:    reference,
			Interval: time.Duration(settings.IntervalMS) * time.Millisecond,
		})
	}
	live.mu.Lock()
	live.monitor = monitor
	live.monitorThought = ""
	live.monitorTools = nil
	live.mu.Unlock()
	if monitor != nil {
		monitor.StartTurn(prompt)
	}
	return monitor, nil
}

func (r *Runtime) newMonitor(live *liveSession, monitorConfig sessionmonitor.Config) *sessionmonitor.Monitor {
	return sessionmonitor.New(sessionmonitor.Options{
		Config:    monitorConfig,
		SessionID: live.session.SessionID,
		ClientFor: r.models.Client,
		ReadProjectID: func() *string {
			return live.session.ProjectID
		},
		ReadTurn: func() (string, []sessionmonitor.ToolUse) {
			live.mu.Lock()
			defer live.mu.Unlock()
			return live.monitorThought, slices.Clone(live.monitorTools)
		},
		QueryMemory: func(ctx context.Context, projectID *string, query string, limit int) ([]sessionmonitor.Candidate, error) {
			return r.queryMonitorMemory(ctx, live.session.SessionID, projectID, query, limit)
		},
		Delivered: func() []string {
			live.mu.Lock()
			defer live.mu.Unlock()
			ids := make([]string, 0, len(live.delivered))
			for id := range live.delivered {
				ids = append(ids, id)
			}
			return ids
		},
		Choose: r.models.Choose,
		Deliver: func(delivery sessionmonitor.Delivery) bool {
			return r.deliverMonitorNote(live, delivery)
		},
		Logger: r.logger,
	})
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
	live.supplements = append(live.supplements, notTheUser+delivery.Content)
	return true
}

// deliveredMemories reads which memories the Session Monitor has already given
// a session, from the notes in its record, so that a restarted node remembers.
func (r *Runtime) deliveredMemories(sessionID string) map[string]bool {
	delivered := map[string]bool{}
	if r.recordDB == nil {
		return delivered
	}
	events, err := r.recordDB.ReadEvents(context.Background(), hubdb.EventQuery{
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
	result, err := r.HarnessTool(ctx, "memory_search", map[string]any{
		"query": query, "limit": limit, "exclude_session_id": sessionID,
	}, projectID)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Units []struct {
			ID       string `json:"id"`
			Content  string `json:"content"`
			StatedAt string `json:"stated_at"`
		} `json:"units"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		return nil, fmt.Errorf("decode memory search result: %w", err)
	}
	candidates := make([]sessionmonitor.Candidate, 0, len(parsed.Units))
	for _, unit := range parsed.Units {
		candidates = append(candidates, sessionmonitor.Candidate{UnitID: unit.ID, StatedAt: unit.StatedAt, Content: unit.Content})
	}
	return candidates, nil
}

// observeMonitor keeps the monitor's evidence limited to the current turn's
// thinking and recent tool calls. It does not feed tool results to the model.
func (live *liveSession) observeMonitor(event agent.Event) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.monitor == nil {
		return
	}
	switch event.Kind {
	case agent.EventThought:
		live.monitorThought += event.Text
	case agent.EventToolCall:
		live.monitorTools = append(live.monitorTools, sessionmonitor.ToolUse{
			Name: event.ToolName, Title: tools.Title(event.ToolInput), Input: string(event.ToolInput),
		})
	}
}
