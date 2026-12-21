package runtime

import (
	"context"

	"github.com/minetake01/pi-nest/node-go/internal/approval"
)

func (r *Runtime) RequestApproval(ctx context.Context, request approval.Request) (approval.Decision, error) {
	key := request.SessionID + ":" + request.RequestID
	channel := make(chan approval.Decision, 1)
	r.mu.Lock()
	r.pending[key] = channel
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.pending, key)
		r.mu.Unlock()
	}()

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
	r.notify("session.permission_requested", params)

	select {
	case decision := <-channel:
		return decision, nil
	case <-ctx.Done():
		return approval.DecisionCancelled, ctx.Err()
	}
}

func (r *Runtime) respondPermission(sessionID, requestID, decision string) bool {
	key := sessionID + ":" + requestID
	r.mu.Lock()
	channel := r.pending[key]
	r.mu.Unlock()
	if channel == nil {
		return false
	}
	switch decision {
	case "allow_once", "reject_once":
		select {
		case channel <- approval.Decision(decision):
		default:
		}
		return true
	default:
		return false
	}
}
