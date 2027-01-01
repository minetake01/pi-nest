package runtime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/live"
	"github.com/minetake01/pod-harness/backend/internal/model"
)

// sideUsage is what is known of a model call beside a conversation.
func sideUsage(purpose string, call *model.Call) *domain.SideUsagePayload {
	payload := &domain.SideUsagePayload{
		Purpose: purpose, Model: call.Model.String(), CostUSD: call.CostUSD, Account: call.Account,
		StartedAt: domain.Timestamp(call.StartedAt), DurationMS: call.Duration.Milliseconds(),
	}
	if usage := call.Usage; usage != nil {
		payload.InputTokens, payload.OutputTokens, payload.CacheReadTokens = &usage.InputTokens, &usage.OutputTokens, &usage.CacheReadTokens
	}
	return payload
}

// recordSide records a model call beside the conversation; call is nil when it
// failed.
func (r *Runtime) recordSide(session *live.Session, purpose string, call *model.Call) {
	if call == nil {
		return
	}
	if err := session.Record(context.Background(), domain.ActorSystem, "side_usage", sideUsage(purpose, call)); err != nil {
		r.logger(fmt.Sprintf("[node] %v", err))
	}
}

// handleRecordSpeech records the call that heard what is said to a session. Only
// the GUI knows both: another node may have heard it, before the session began.
func (r *Runtime) handleRecordSpeech(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string                  `json:"session_id"`
		Call      domain.SideUsagePayload `json:"call"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	params.Call.Purpose = domain.SideSpeech
	if err := session.Record(ctx, domain.ActorSystem, "side_usage", params.Call); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}
