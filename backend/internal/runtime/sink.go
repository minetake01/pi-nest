package runtime

import (
	"context"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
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
		payload := hubclient.UserMessagePayload{Text: event.Text}
		for _, image := range event.Images {
			payload.Attachments = append(payload.Attachments, hubclient.PromptAttachment{
				Name: image.Name, MIMEType: image.MIMEType, Kind: "image", Size: len(image.Data), SHA256: image.SHA256,
			})
		}
		_, err := recorder.Append(ctx, hubclient.ActorUser, "user_message", payload)
		return err
	case agent.EventThought:
		_, err := recorder.Append(ctx, hubclient.ActorAgent, "thought", hubclient.ThoughtPayload{Text: event.Text})
		return err
	case agent.EventAssistantMessage:
		_, err := recorder.Append(ctx, hubclient.ActorAgent, "assistant_message", hubclient.AssistantMessagePayload{Text: event.Text, Images: imagesOf(event)})
		return err
	case agent.EventToolCall:
		_, err := recorder.Append(ctx, hubclient.ActorAgent, "tool_call", hubclient.ToolCallPayload{
			ToolCallID: event.ToolCallID,
			Name:       event.ToolName,
			Kind:       hubclient.ToolKindForName(event.ToolName),
			Title:      event.ToolName,
			Input:      event.ToolInput,
		})
		return err
	case agent.EventToolResult:
		payload := hubclient.ToolResultPayload{
			ToolCallID: event.ToolCallID,
			Name:       event.ToolName,
			Status:     event.ToolStatus,
			Text:       event.Text,
			Images:     imagesOf(event),
		}
		if event.Outcome != nil {
			payload.Outcome = &hubclient.OutcomePayload{Kind: string(event.Outcome.Kind), ExitCode: event.Outcome.ExitCode, Signal: event.Outcome.Signal}
		}
		if event.Ran != nil {
			took := event.Ran.Duration.Milliseconds()
			payload.StartedAt, payload.DurationMS = domain.Timestamp(event.Ran.StartedAt), &took
		}
		_, err := recorder.Append(ctx, hubclient.ActorAgent, "tool_result", payload)
		return err
	case agent.EventPermission:
		actor := hubclient.ActorGate
		if event.DecidedBy == "user" {
			actor = hubclient.ActorUser
		}
		_, err := recorder.Append(ctx, actor, "permission", hubclient.PermissionPayload{
			RequestID: event.RequestID,
			ToolName:  event.ToolName,
			Title:     event.Title,
			Command:   event.Command,
			Decision:  event.Decision,
			DecidedBy: event.DecidedBy,
			Reason:    event.Reason,
		})
		return err
	case agent.EventCompaction:
		_, err := recorder.Append(ctx, hubclient.ActorSystem, "compaction", hubclient.CompactionPayload{Summary: event.Text})
		return err
	case agent.EventRetry:
		_, err := recorder.Append(ctx, hubclient.ActorSystem, "retry", hubclient.RetryPayload{
			Text:    event.Text,
			Attempt: event.Attempt,
			DelayMS: event.DelayMS,
		})
		return err
	case agent.EventTurnUsage:
		usage, call := event.Usage, event.Call
		payload := hubclient.TurnUsagePayload{
			Model:            event.Model,
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CacheReadTokens:  usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			ReasoningTokens:  usage.ReasoningTokens,
			TotalTokens:      usage.TotalTokens,
			CostUSD:          usage.CostUSD,
			Turn:             call.Turn,
			StartedAt:        domain.Timestamp(call.StartedAt),
			DurationMS:       call.Duration.Milliseconds(),
			Account:          call.Account,
		}
		if call.FirstToken != nil {
			first := call.FirstToken.Milliseconds()
			payload.FirstTokenMS = &first
		}
		_, err := recorder.Append(ctx, hubclient.ActorSystem, "turn_usage", payload)
		return err
	}
	return nil
}

func imagesOf(event agent.Event) []hubclient.Image {
	images := make([]hubclient.Image, 0, len(event.Images))
	for _, image := range event.Images {
		images = append(images, hubclient.Image{Name: image.Name, MIMEType: image.MIMEType, Size: len(image.Data), SHA256: image.SHA256})
	}
	return images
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
	s.runtime.tellOwn("session.stream", params)
	return nil
}
