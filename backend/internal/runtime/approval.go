package runtime

import (
	"context"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

type pendingPermission struct {
	sessionID string
	requestID string
	// request is what a person is shown.
	request trust.Signed
	decided chan approval.Result
}

// Authorize reads the mode and the judge for each request, so that a change
// also applies to the turn that is running.
func (r *Runtime) Authorize(ctx context.Context, request approval.Request) (approval.Result, error) {
	if request.Verdict != nil && request.Verdict.By != r.nodeConfig().JudgeModel {
		// Another judge was chosen while the request waited for its turn.
		request.Verdict = nil
	}
	gate, err := approval.NewGate(approval.Mode(r.approvalMode()), r.judge(request.SessionID), r)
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
	if judge == nil || r.approvalMode() != config.ApprovalAutoSafe {
		return nil
	}
	verdict.Safe, verdict.Reason, verdict.Err = judge.Judge(ctx, request)
	return verdict
}

func (r *Runtime) RequestApproval(ctx context.Context, request approval.Request) (approval.Result, error) {
	// The ask is a fact before its answer is, so the record shows an ask even
	// one that never got one. The judge's own path stays quiet: a call the
	// decision model allowed asked nobody.
	if live, err := r.liveSession(request.SessionID); err == nil {
		text := request.Title
		if text == "" {
			text = request.Command
		}
		_ = live.recorder.append(ctx, domain.ActorAgent, "permission_requested", domain.PermissionRequestedPayload{
			Text:      text,
			RequestID: request.RequestID,
			ToolName:  request.ToolName,
			Title:     request.Title,
			Command:   request.Command,
		})
	}
	options := make([]map[string]any, 0, len(request.Options))
	for _, option := range request.Options {
		options = append(options, map[string]any{"option_id": option.OptionID, "name": option.Name, "kind": option.Kind})
	}
	params := map[string]any{
		"session_id": request.SessionID,
		"request_id": request.RequestID,
		"tool_name":  request.ToolName,
		"title":      request.Title,
		"options":    options,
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
	key := request.SessionID + ":" + request.RequestID
	channel := make(chan approval.Result, 1)
	r.mu.Lock()
	pending := pendingPermission{sessionID: request.SessionID, requestID: request.RequestID, request: signed, decided: channel}
	r.pending[key] = pending
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.pending, key)
		r.mu.Unlock()
		r.record.SessionsChanged()
	}()
	if r.approvalMode() == config.ApprovalAllowAll {
		// The mode changed before allowPending could see this request.
		return approval.AllowedAll, nil
	}
	r.record.SessionsChanged()
	r.tellAsk(pending)

	select {
	case result := <-channel:
		return result, nil
	case <-ctx.Done():
		return approval.Result{}, ctx.Err()
	}
}

// allowPending answers the requests that were waiting when the mode became
// allow_all.
func (r *Runtime) allowPending() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, pending := range r.pending {
		select {
		case pending.decided <- approval.AllowedAll:
		default:
		}
	}
}

// respondPermission takes a decision only on the request the person saw, which
// digest names: ids can repeat.
func (r *Runtime) respondPermission(sessionID, requestID, digest, decision string) bool {
	key := sessionID + ":" + requestID
	r.mu.Lock()
	pending, ok := r.pending[key]
	r.mu.Unlock()
	if !ok || pending.request.Digest() != digest {
		return false
	}
	switch decision {
	case "allow_once", "reject_once":
		select {
		case pending.decided <- approval.Result{Decision: approval.Decision(decision), DecidedBy: "user"}:
		default:
		}
		return true
	default:
		return false
	}
}

// tellAsk lets the Hub show that a session waits. What it asks is between the
// node and the GUIs.
func (r *Runtime) tellAsk(pending pendingPermission) {
	r.tellHub("session.permission_requested", map[string]any{"session_id": pending.sessionID, "request_id": pending.requestID})
}

func (r *Runtime) waitingPermissions() []trust.Signed {
	r.mu.Lock()
	defer r.mu.Unlock()
	waiting := []trust.Signed{}
	for _, pending := range r.pending {
		waiting = append(waiting, pending.request)
	}
	return waiting
}
