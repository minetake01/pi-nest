package runtime

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/live"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
)

// startMonitor begins watching one turn, unless the monitor is off. The end of the
// turn closes it.
func (r *Runtime) startMonitor(session *live.Session, prompt string) error {
	settings := r.monitorConfig()
	if settings.Type == "" {
		return nil
	}
	reference, err := model.ParseReference(settings.Model)
	if err != nil {
		return fmt.Errorf("Session Monitor のモデル: %w", err)
	}
	project := session.View().ProjectID
	session.Watch(sessionmonitor.Watch(sessionmonitor.Options{
		Config: sessionmonitor.Config{
			Type: settings.Type, Model: reference, Interval: time.Duration(settings.IntervalMS) * time.Millisecond,
		},
		SessionID: session.ID,
		Prompt:    strings.TrimSpace(prompt),
		Ask: func(ctx context.Context, request model.Request) (*model.Response, error) {
			response, call, err := r.models.Ask(ctx, request)
			r.recordSide(session, domain.SideSessionMonitor, call)
			return response, err
		},
		Choose: func(ctx context.Context, reference model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, error) {
			answer, call, err := r.models.Choose(ctx, reference, question)
			r.recordSide(session, domain.SideSessionMonitor, call)
			return answer, err
		},
		QueryMemory: func(ctx context.Context, query string, limit int) ([]sessionmonitor.Candidate, error) {
			return r.queryMonitorMemory(ctx, session.ID, project, query, limit)
		},
		Delivered: session.Delivered,
		Deliver: func(note sessionmonitor.Delivery) bool {
			taken, err := session.Deliver(note)
			if err != nil {
				r.logger(fmt.Sprintf("[session-monitor] record note: %v", err))
			}
			return taken
		},
		Logger: r.logger,
	}))
	return nil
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
