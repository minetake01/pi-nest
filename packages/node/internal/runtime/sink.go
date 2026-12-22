package runtime

import (
	"context"

	"github.com/minetake01/pi-nest/node/internal/agent"
	"github.com/minetake01/pi-nest/node/internal/hub"
)

type hubSink struct {
	runtime *Runtime
	live    *liveSession
}

func (s *hubSink) Record(ctx context.Context, session *agent.Session, event agent.Event) error {
	s.live.observeMonitor(event)
	recorder := s.live.recorder
	switch event.Kind {
	case agent.EventUserMessage:
		payload := hub.UserMessagePayload{Text: event.Text}
		for _, image := range event.Images {
			payload.Attachments = append(payload.Attachments, hub.PromptAttachment{
				Name: image.Name, MIMEType: image.MIMEType, Kind: "image", Size: len(image.Data),
			})
		}
		_, err := recorder.Append(ctx, hub.ActorUser, "user_message", payload)
		return err
	case agent.EventThought:
		_, err := recorder.Append(ctx, hub.ActorAgent, "thought", hub.ThoughtPayload{Text: event.Text})
		return err
	case agent.EventAssistantMessage:
		_, err := recorder.Append(ctx, hub.ActorAgent, "assistant_message", hub.AssistantMessagePayload{Text: event.Text})
		return err
	case agent.EventToolCall:
		_, err := recorder.Append(ctx, hub.ActorAgent, "tool_call", hub.ToolCallPayload{
			ToolCallID: event.ToolCallID,
			Name:       event.ToolName,
			Kind:       hub.ToolKindForName(event.ToolName),
			Title:      event.ToolName,
			Input:      event.ToolInput,
		})
		return err
	case agent.EventToolResult:
		_, err := recorder.Append(ctx, hub.ActorAgent, "tool_result", hub.ToolResultPayload{
			ToolCallID: event.ToolCallID,
			Name:       event.ToolName,
			Status:     event.ToolStatus,
			Text:       event.Text,
		})
		return err
	case agent.EventPermission:
		actor := hub.ActorGate
		if event.DecidedBy == "user" {
			actor = hub.ActorUser
		}
		_, err := recorder.Append(ctx, actor, "permission", hub.PermissionPayload{
			RequestID: event.RequestID,
			ToolName:  event.ToolName,
			Title:     event.Title,
			Command:   event.Command,
			Decision:  event.Decision,
			DecidedBy: event.DecidedBy,
			Reason:    event.Reason,
		})
		return err
	case agent.EventTurnUsage:
		payload := hub.TurnUsagePayload{}
		if event.Usage != nil {
			payload.InputTokens = event.Usage.InputTokens
			payload.OutputTokens = event.Usage.OutputTokens
			payload.CacheReadTokens = event.Usage.CacheReadTokens
			payload.CacheWriteTokens = event.Usage.CacheWriteTokens
			payload.ReasoningTokens = &event.Usage.ReasoningTokens
			payload.TotalTokens = event.Usage.TotalTokens
			payload.CostUSD = event.Usage.CostUSD
		}
		if event.Model != "" {
			modelValue := event.Model
			payload.Model = &modelValue
		}
		_, err := recorder.Append(ctx, hub.ActorSystem, "turn_usage", payload)
		return err
	}
	return nil
}

func (s *hubSink) Stream(_ context.Context, session *agent.Session, notification agent.StreamNotification) error {
	params := map[string]any{
		"session_id": session.SessionID,
		"kind":       notification.Kind,
	}
	if notification.Text != "" {
		params["text"] = notification.Text
	}
	if notification.ToolCallID != "" {
		params["tool_call_id"] = notification.ToolCallID
	}
	if notification.ToolName != "" {
		params["tool_name"] = notification.ToolName
	}
	if notification.ToolStatus != "" {
		params["tool_status"] = notification.ToolStatus
	}
	s.runtime.notify("session.stream", params)
	return nil
}
