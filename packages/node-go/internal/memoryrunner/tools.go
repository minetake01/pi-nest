package memoryrunner

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
)

func memoryTools(client *hub.Client, runID string) []tools.Tool {
	return []tools.Tool{
		&runnerTool{
			client: client, runID: runID, name: "events_after",
			description: "Forward-scan canonical events across all sessions after a Hub seq cursor (Memory Runner only).",
			schema:      json.RawMessage(`{"type":"object","properties":{"after_seq":{"type":"integer","minimum":0},"project_id":{"type":"string"},"kinds":{"type":"array","items":{"type":"string"}},"limit":{"type":"integer","minimum":1,"maximum":500}},"required":["after_seq"]}`),
		},
		&runnerTool{
			client: client, runID: runID, name: "memory_apply_patch",
			description: "Apply an idempotent MemoryPatch (put / retire) with Fail-Fast source citation verification (Memory Runner only).",
			schema:      json.RawMessage(`{"type":"object","properties":{"patch_id":{"type":"string"},"ops":{"type":"array"}},"required":["patch_id","ops"]}`),
		},
	}
}

type runnerTool struct {
	client      *hub.Client
	runID       string
	name        string
	description string
	schema      json.RawMessage
}

func (t *runnerTool) Name() string { return t.name }

func (t *runnerTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: t.description, Parameters: t.schema}
}

func (t *runnerTool) Execute(ctx context.Context, raw json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	args := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return tools.Result{Text: fmt.Sprintf("Invalid %s arguments: %v", t.name, err), IsError: true}, nil
		}
	}
	result, err := t.client.MemoryRunnerTool(ctx, t.runID, t.name, args)
	if err != nil {
		return tools.Result{Text: fmt.Sprintf("%s failed: %v", t.name, err), IsError: true}, nil
	}
	return tools.Result{Text: string(result)}, nil
}
