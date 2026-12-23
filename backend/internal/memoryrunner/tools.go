package memoryrunner

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// definitions are the tools only the runner has. Writing memory is not
// reachable from any connection to the Hub.
var definitions = []model.ToolDefinition{
	{
		Name:        "events_after",
		Description: "Forward-scan canonical events across all sessions after a Hub seq.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"after_seq":{"type":"integer","minimum":0},"project_id":{"type":"string"},"kinds":{"type":"array","items":{"type":"string"}},"limit":{"type":"integer","minimum":1,"maximum":500}},"required":["after_seq"]}`),
	},
	{
		Name:        "memory_apply_patch",
		Description: "Change memory with one idempotent patch. A put adds a unit with verified source citations and may supersede older units of the same scope; a retire removes a unit. All operations of a patch must target the same scope.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"patch_id":{"type":"string"},"ops":{"type":"array","items":{"type":"object","properties":{
			"op":{"type":"string","enum":["put","retire"]},
			"unit":{"type":"object","description":"For put.","properties":{
				"id":{"type":"string","description":"A new, stable, descriptive slug."},
				"scope":{"type":"string","description":"global or project:<project_id>"},
				"content":{"type":"string"},
				"sources":{"type":"array","items":{"type":"object","properties":{"event_id":{"type":"string"},"stated_at":{"type":"string"},"quote":{"type":"string"}},"required":["event_id","stated_at","quote"]}},
				"supersedes":{"type":"array","items":{"type":"string"},"description":"Ids of units this one replaces; empty when none."}
			},"required":["id","scope","content","sources","supersedes"]},
			"id":{"type":"string","description":"For retire: the unit id."},
			"reason":{"type":"string","description":"For retire."}
		},"required":["op"]}}},"required":["patch_id","ops"]}`),
	},
}

type runnerTool struct {
	hub        Hub
	runID      string
	definition model.ToolDefinition
}

func (t *runnerTool) Name() string { return t.definition.Name }

func (t *runnerTool) Definition() model.ToolDefinition { return t.definition }

func (t *runnerTool) Execute(ctx context.Context, raw json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	args := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return tools.Result{Text: fmt.Sprintf("Invalid %s arguments: %v", t.Name(), err), IsError: true}, nil
		}
	}
	result, err := t.hub.RunnerTool(ctx, t.runID, t.Name(), args)
	if err != nil {
		return tools.Result{Text: fmt.Sprintf("%s failed: %v", t.Name(), err), IsError: true}, nil
	}
	return tools.Result{Text: string(result)}, nil
}
