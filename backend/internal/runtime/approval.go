package runtime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/live"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// Authorize reads the mode and the judge for each request, so that a change
// also applies to the turn that is running.
func (r *Runtime) Authorize(ctx context.Context, request approval.Request) (approval.Result, error) {
	if request.Verdict != nil && request.Verdict.By != r.nodeConfig().JudgeModel {
		// Another judge was chosen while the request waited for its turn.
		request.Verdict = nil
	}
	gate, err := approval.NewGate(r.approvalMode(), r.judge(request.SessionID), r)
	if err != nil {
		return approval.Result{}, err
	}
	return gate.Authorize(ctx, request)
}

// JudgeEarly asks the judge if the mode leaves the request to it now. Authorize
// looks at the mode again.
func (r *Runtime) JudgeEarly(ctx context.Context, request approval.Request) *approval.Verdict {
	verdict := &approval.Verdict{By: r.nodeConfig().JudgeModel}
	judge := r.judge(request.SessionID)
	if judge == nil || r.approvalMode() != approval.ModeAutoSafe {
		return nil
	}
	verdict.Safe, verdict.Reason, verdict.Err = judge.Judge(ctx, request)
	return verdict
}

func (r *Runtime) judge(sessionID string) approval.Judge {
	reference, err := model.ParseReference(r.nodeConfig().JudgeModel)
	if err != nil {
		// None is chosen.
		return nil
	}
	return &approval.RuledJudge{Rules: &r.rules, Logger: r.logger, Others: &approval.ModelJudge{Choose: func(ctx context.Context, question model.DecisionQuestion) (model.DecisionAnswer, error) {
		answer, call, err := r.models.Choose(ctx, reference, question)
		if session, err := r.live.Get(sessionID); err == nil {
			r.recordSide(session, domain.SideApproval, call)
		}
		if err != nil {
			r.logger(fmt.Sprintf("[approval] %s: %v", reference.String(), err))
		}
		return answer, err
	}}}
}

func (r *Runtime) RequestApproval(ctx context.Context, request approval.Request) (approval.Result, error) {
	// The ask is a fact before its answer is, so the record shows an ask even
	// one that never got one. The judge's own path stays quiet: a call the
	// decision model allowed asked nobody.
	if session, err := r.live.Get(request.SessionID); err == nil {
		text := request.Title
		if text == "" {
			text = request.Command
		}
		_ = session.Record(ctx, domain.ActorAgent, "permission_requested", domain.PermissionRequestedPayload{
			Text:      text,
			RequestID: request.RequestID,
			ToolName:  request.ToolName,
			Title:     request.Title,
			Command:   request.Command,
		})
	}
	params := map[string]any{
		"session_id": request.SessionID,
		"request_id": request.RequestID,
		"tool_name":  request.ToolName,
		"title":      request.Title,
	}
	if request.Command != "" {
		params["command"] = request.Command
	}
	if request.Description != "" {
		params["description"] = request.Description
	}
	signed, err := r.key.Sign(trust.PurposePermission, params)
	if err != nil {
		return approval.Result{}, err
	}
	ask, done := r.live.Ask(request.SessionID, request.RequestID, signed)
	defer func() {
		done()
		r.record.SessionsChanged()
	}()
	if r.approvalMode() == approval.ModeAllowAll {
		// The mode changed before AllowAll could see this request.
		return approval.AllowedAll, nil
	}
	r.record.SessionsChanged()
	r.tellAsk(ask)

	select {
	case result := <-ask.Answer():
		return result, nil
	case <-ctx.Done():
		return approval.Result{}, ctx.Err()
	}
}

// tellAsk lets the Hub show that a session waits. What it asks is between the
// node and the GUIs.
func (r *Runtime) tellAsk(ask *live.Ask) {
	r.tellHub("session.permission_requested", map[string]any{"session_id": ask.SessionID, "request_id": ask.RequestID})
}

func (r *Runtime) handlePermissions() any {
	shown := []trust.Signed{}
	for _, ask := range r.live.Waiting("") {
		shown = append(shown, ask.Shown)
	}
	return map[string]any{"permissions": shown}
}

func (r *Runtime) handlePermissionRespond(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string            `json:"session_id"`
		RequestID string            `json:"request_id"`
		Request   string            `json:"request"`
		Decision  approval.Decision `json:"decision"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return map[string]any{"ok": r.live.Decide(params.SessionID, params.RequestID, params.Request, params.Decision)}, nil
}
