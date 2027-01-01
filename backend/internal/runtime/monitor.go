package runtime

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/harness"
	"github.com/minetake01/pod-harness/backend/internal/live"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/picture"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
	"github.com/minetake01/pod-harness/backend/internal/sessionmonitor"
)

// startMonitor begins watching one turn, unless the monitor is off. The end of the
// turn closes it.
func (r *Runtime) startMonitor(session *live.Session, prompt string, images []model.Image) error {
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
		Images: func(ctx context.Context) []model.Image {
			return r.monitorImages(ctx, settings.Type, reference, images)
		},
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
		Known: session.KnownMemories,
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

// monitorImages makes the images the user attached ones that the monitor's model
// takes. A model not known to look at images gets none: the text alone still
// tells it something, while a refused call tells it nothing.
func (r *Runtime) monitorImages(ctx context.Context, monitor string, reference model.Reference, images []model.Image) []model.Image {
	if len(images) == 0 {
		return nil
	}
	fit := picture.FitDecision
	if monitor == "decision" {
		if !r.models.DecidesOnImages(ctx, reference) {
			return nil
		}
	} else {
		if limits := r.models.Limits(reference); limits == nil || !limits.Images {
			return nil
		}
		fit = func(image model.Image) (model.Image, error) {
			fitted, _, err := picture.Fit(image)
			return fitted, err
		}
	}
	fitted := []model.Image{}
	for _, image := range images {
		shown, err := fit(image)
		if err != nil {
			r.logger(fmt.Sprintf("[session-monitor] image %s left out: %v", image.Name, err))
			continue
		}
		fitted = append(fitted, shown)
	}
	return fitted
}

// knownMemories finds out which memories a session has when it is loaded: those
// the Session Monitor gave it, from its record, and those its agent looked up, from
// its messages. Those from before a compaction count too: the session keeps them.
func (r *Runtime) knownMemories(session *agent.Session) map[string]bool {
	known := map[string]bool{}
	for _, message := range session.Messages {
		for _, content := range message.Content {
			if result := content.ToolResult; result != nil {
				for _, id := range harness.MemoriesIn(result.Name, result.Text) {
					known[id] = true
				}
			}
		}
	}
	if r.recordDB == nil {
		return known
	}
	events, err := r.recordDB.ReadEvents(context.Background(), recorddb.EventQuery{
		SessionID: &session.SessionID, Kinds: []string{"session_monitor_note"}, Limit: 5000,
	})
	if err != nil {
		r.logger(fmt.Sprintf("[session-monitor] read known memories: %v", err))
		return known
	}
	for _, event := range events {
		ids, _ := event.Payload["unit_ids"].([]any)
		for _, id := range ids {
			if id, ok := id.(string); ok {
				known[id] = true
			}
		}
	}
	return known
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
