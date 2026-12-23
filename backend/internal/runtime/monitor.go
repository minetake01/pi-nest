package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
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
			tools := append([]sessionmonitor.ToolUse(nil), live.monitorTools...)
			return live.monitorThought, tools
		},
		QueryMemory: r.queryMonitorMemory,
		Decide: func(ctx context.Context, reference model.Reference, body map[string]any) (map[string]any, error) {
			client, err := r.models.DecisionClient(ctx, reference)
			if err != nil {
				return nil, err
			}
			return client.Decide(ctx, body)
		},
		Deliver: func(delivery sessionmonitor.Delivery) bool {
			live.mu.Lock()
			defer live.mu.Unlock()
			if !live.running {
				return false
			}
			if _, err := live.recorder.Append(context.Background(), hubclient.ActorMonitor, "session_monitor_note", hubclient.SessionMonitorNotePayload{
				Phase:      string(delivery.Phase),
				ModelType:  delivery.ModelType,
				Model:      delivery.Model,
				Content:    delivery.Content,
				UnitIDs:    delivery.UnitIDs,
				DurationMS: delivery.DurationMS,
				Confidence: delivery.Confidence,
			}); err != nil {
				r.logger(fmt.Sprintf("[session-monitor] record note: %v", err))
				return false
			}
			live.supplements = append(live.supplements, delivery.Content)
			return true
		},
		Logger: r.logger,
	})
}

func (r *Runtime) queryMonitorMemory(ctx context.Context, projectID, query string, limit int) ([]sessionmonitor.Candidate, error) {
	result, err := r.client.HarnessTool(ctx, "memory_search", map[string]any{
		"query": query, "limit": limit, "project_id": projectID,
	}, &projectID)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Units []struct {
			ID      string `json:"id"`
			Scope   string `json:"scope"`
			Content string `json:"content"`
		} `json:"units"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		return nil, fmt.Errorf("decode memory search result: %w", err)
	}
	candidates := make([]sessionmonitor.Candidate, 0, len(parsed.Units))
	for _, unit := range parsed.Units {
		if unit.Scope != "project:"+projectID {
			continue
		}
		candidates = append(candidates, sessionmonitor.Candidate{UnitID: unit.ID, Scope: unit.Scope, Content: unit.Content})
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
			Name: event.ToolName, Title: event.ToolName, Input: string(event.ToolInput),
		})
	}
}
