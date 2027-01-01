package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/model"
)

// RelayName is the tool that calls the tools a session did not begin with.
const RelayName = "call_added_tool"

// RelayTool passes a call on to another tool. A session keeps the tool definitions
// it began with, and a provider takes calls only to those, so a tool that is added
// later is called through this one. It is approved like a direct call.
type RelayTool struct{ Tools *Registry }

func (RelayTool) Name() string { return RelayName }

func (RelayTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        RelayName,
		Description: "Call a tool that became available during the conversation. Use it only for the tools that a message from Pod Harness tells you to call this way; call all others directly.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"The name of the tool."},"arguments":{"type":"object","description":"The arguments, by the definition of that tool."}},"required":["name","arguments"]}`),
	}
}

func relayed(raw json.RawMessage) (model.ToolCall, error) {
	var args struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return model.ToolCall{}, err
	}
	if args.Name == "" || args.Name == RelayName {
		return model.ToolCall{}, fmt.Errorf("name must be the tool to call")
	}
	if len(args.Arguments) == 0 {
		args.Arguments = json.RawMessage(`{}`)
	}
	return model.ToolCall{Name: args.Name, Arguments: args.Arguments}, nil
}

func (t RelayTool) Execute(ctx context.Context, raw json.RawMessage, env *Environment) (Result, error) {
	call, err := relayed(raw)
	if err != nil {
		return Result{Text: fmt.Sprintf("Invalid %s arguments: %v", RelayName, err), IsError: true}, nil
	}
	call.ID = env.CallID
	return t.Tools.Execute(ctx, call, env)
}

func (t RelayTool) ApprovalRequest(call model.ToolCall) (approval.Request, bool) {
	inner, err := relayed(call.Arguments)
	if err != nil {
		return approval.Request{}, false
	}
	inner.ID = call.ID
	tool, _ := t.Tools.Get(inner.Name)
	candidate, ok := tool.(ApprovalCandidate)
	if !ok {
		return approval.Request{}, false
	}
	return candidate.ApprovalRequest(inner)
}
