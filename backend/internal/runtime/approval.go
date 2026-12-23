package runtime

import (
	"context"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

type pendingPermission struct {
	digest  string
	decided chan approval.Decision
}

func (r *Runtime) RequestApproval(ctx context.Context, request approval.Request) (approval.Decision, error) {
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
		return approval.DecisionCancelled, err
	}
	key := request.SessionID + ":" + request.RequestID
	channel := make(chan approval.Decision, 1)
	r.mu.Lock()
	r.pending[key] = pendingPermission{digest: signed.Digest(), decided: channel}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.pending, key)
		r.mu.Unlock()
	}()
	r.notify("session.permission_requested", map[string]any{
		"session_id": request.SessionID, "request_id": request.RequestID, "request": signed,
	})

	select {
	case decision := <-channel:
		return decision, nil
	case <-ctx.Done():
		return approval.DecisionCancelled, ctx.Err()
	}
}

// respondPermission takes a decision only on the request the person saw, which
// digest names: ids can repeat.
func (r *Runtime) respondPermission(sessionID, requestID, digest, decision string) bool {
	key := sessionID + ":" + requestID
	r.mu.Lock()
	pending, ok := r.pending[key]
	r.mu.Unlock()
	if !ok || pending.digest != digest {
		return false
	}
	switch decision {
	case "allow_once", "reject_once":
		select {
		case pending.decided <- approval.Decision(decision):
		default:
		}
		return true
	default:
		return false
	}
}
