package runtime

import (
	"context"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

type recordSink struct {
	runtime *Runtime
	live    *liveSession
}

func (s *recordSink) Record(ctx context.Context, session *agent.Session, event agent.Event) error {
	s.live.mu.Lock()
	s.live.seen = *session
	s.live.mu.Unlock()
	s.live.observeMonitor(event)
	recorder := s.live.recorder
	switch event.Kind {
	case agent.EventUserMessage:
		payload := domain.UserMessagePayload{Text: event.Text}
		for _, image := range event.Images {
			payload.Attachments = append(payload.Attachments, domain.Attachment{
				Name: image.Name, MIMEType: image.MIMEType, Kind: "image", Size: len(image.Data), SHA256: image.SHA256,
			})
		}
		return recorder.append(ctx, domain.ActorUser, "user_message", payload)
	case agent.EventThought:
		return recorder.append(ctx, domain.ActorAgent, "thought", domain.ThoughtPayload{Text: event.Text})
	case agent.EventAssistantMessage:
		return recorder.append(ctx, domain.ActorAgent, "assistant_message", domain.AssistantMessagePayload{Text: event.Text, Images: imagesOf(event)})
	case agent.EventToolCall:
		return recorder.append(ctx, domain.ActorAgent, "tool_call", domain.ToolCallPayload{
			ToolCallID: event.ToolCallID,
			Name:       event.ToolName,
			Kind:       tools.KindOf(event.ToolName),
			Title:      tools.Title(event.ToolInput),
			Input:      event.ToolInput,
		})
	case agent.EventToolResult:
		payload := domain.ToolResultPayload{
			ToolCallID: event.ToolCallID,
			Name:       event.ToolName,
			Status:     event.ToolStatus,
			Text:       event.Text,
			Images:     imagesOf(event),
		}
		if event.Outcome != nil {
			payload.Outcome = &domain.OutcomePayload{Kind: string(event.Outcome.Kind), ExitCode: event.Outcome.ExitCode, Signal: event.Outcome.Signal}
		}
		if event.Ran != nil {
			took := event.Ran.Duration.Milliseconds()
			payload.StartedAt, payload.DurationMS = domain.Timestamp(event.Ran.StartedAt), &took
		}
		return recorder.append(ctx, domain.ActorAgent, "tool_result", payload)
	case agent.EventPermission:
		actor := domain.ActorGate
		if event.DecidedBy == "user" {
			actor = domain.ActorUser
		}
		return recorder.append(ctx, actor, "permission", domain.PermissionPayload{
			RequestID: event.RequestID,
			ToolName:  event.ToolName,
			Title:     event.Title,
			Command:   event.Command,
			Decision:  event.Decision,
			DecidedBy: event.DecidedBy,
			Reason:    event.Reason,
		})
	case agent.EventCompaction:
		return recorder.append(ctx, domain.ActorSystem, "compaction", domain.CompactionPayload{Summary: event.Text})
	case agent.EventRetry:
		return recorder.append(ctx, domain.ActorSystem, "retry", domain.RetryPayload{
			Text:    event.Text,
			Attempt: event.Attempt,
			DelayMS: event.DelayMS,
		})
	case agent.EventTurnUsage:
		call := event.Call
		usage := *call.Usage
		payload := domain.TurnUsagePayload{
			Model:            call.Model.String(),
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CacheReadTokens:  usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			ReasoningTokens:  usage.ReasoningTokens,
			TotalTokens:      usage.TotalTokens,
			CostUSD:          call.CostUSD,
			Turn:             event.Turn,
			StartedAt:        domain.Timestamp(call.StartedAt),
			DurationMS:       call.Duration.Milliseconds(),
			Account:          call.Account,
		}
		if call.FirstToken != nil {
			first := call.FirstToken.Milliseconds()
			payload.FirstTokenMS = &first
		}
		return recorder.append(ctx, domain.ActorSystem, "turn_usage", payload)
	}
	return nil
}

func imagesOf(event agent.Event) []domain.Image {
	images := make([]domain.Image, 0, len(event.Images))
	for _, image := range event.Images {
		images = append(images, domain.Image{Name: image.Name, MIMEType: image.MIMEType, Size: len(image.Data), SHA256: image.SHA256})
	}
	return images
}

func (s *recordSink) Stream(_ context.Context, session *agent.Session, notification agent.StreamNotification) error {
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
	s.runtime.record.Tell(session.SessionID, "session.stream", params)
	return nil
}
