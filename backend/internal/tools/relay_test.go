package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/model"
)

type addedTool struct{}

func (addedTool) Name() string                     { return "added" }
func (addedTool) Definition() model.ToolDefinition { return model.ToolDefinition{Name: "added"} }
func (addedTool) Execute(_ context.Context, args json.RawMessage, env *Environment) (Result, error) {
	return Result{Text: env.CallID + string(args)}, nil
}
func (addedTool) ApprovalRequest(call model.ToolCall) (approval.Request, bool) {
	return approval.Request{ToolName: "added", Command: string(call.Arguments)}, true
}

func TestARelayedCallIsApprovedAndRunLikeADirectOne(t *testing.T) {
	registry := NewRegistry(addedTool{}, ReadTool{})
	relay := RelayTool{registry}
	registry.Register(relay)
	args := json.RawMessage(`{"name":"added","arguments":{"a":1}}`)
	request, asks := relay.ApprovalRequest(model.ToolCall{ID: "c", Name: RelayName, Arguments: args})
	if !asks || request.ToolName != "added" || request.Command != `{"a":1}` {
		t.Errorf("approval = %+v, %v", request, asks)
	}
	result, err := registry.Execute(context.Background(), model.ToolCall{ID: "c", Name: RelayName, Arguments: args}, &Environment{CallID: "c"})
	if err != nil || result.IsError || result.Text != `c{"a":1}` {
		t.Errorf("result = %+v, %v", result, err)
	}
	for _, bad := range []string{`{}`, `[]`, `{"name":"call_added_tool","arguments":{}}`, `{"name":"gone","arguments":{}}`} {
		result, err := relay.Execute(context.Background(), json.RawMessage(bad), &Environment{})
		if err != nil || !result.IsError {
			t.Errorf("%s = %+v, %v", bad, result, err)
		}
	}
}
