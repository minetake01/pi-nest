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
		Description: "Read events of all sessions in the order they were recorded, starting after a seq. Event text is capped at 2000 characters; use event_get for one event's complete text.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"after_seq":{"type":"integer","minimum":0,"description":"The seq of the last event you have seen."},"project_id":{"type":"string","description":"Only events of this project's sessions."},"kinds":{"type":"array","items":{"type":"string"},"description":"Only these kinds, such as user_message, assistant_message, tool_call or tool_result."},"limit":{"type":"integer","minimum":1,"maximum":500,"description":"Defaults to 200."}},"required":["after_seq"]}`),
	},
	{
		Name:        "memory_apply_patch",
		Description: "Change memory. A put adds a unit; to change an existing unit, put a new one that names it in supersedes. A retire removes a unit that no longer holds and has no replacement. All operations of one patch must target the same scope. Every quote is checked against its event, and if any check fails nothing is changed.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"patch_id":{"type":"string","description":"A new id for each patch. Repeating a patch with the same id and operations changes nothing."},"ops":{"type":"array","items":{"type":"object","properties":{
			"op":{"type":"string","enum":["put","retire"]},
			"unit":{"type":"object","description":"For put.","properties":{
				"id":{"type":"string","description":"A descriptive slug that no unit has used before."},
				"scope":{"type":"string","description":"global or project:<project_id>"},
				"content":{"type":"string","description":"The memory, understandable without the conversation it came from."},
				"sources":{"type":"array","items":{"type":"object","properties":{"event_id":{"type":"string"},"stated_at":{"type":"string","description":"The event's ts, copied exactly."},"quote":{"type":"string","description":"Text copied word for word from the event."}},"required":["event_id","stated_at","quote"]}},
				"supersedes":{"type":"array","items":{"type":"string"},"description":"Ids of units of the same scope that this one replaces; empty when none."}
			},"required":["id","scope","content","sources","supersedes"]},
			"id":{"type":"string","description":"For retire: the unit id."},
			"reason":{"type":"string","description":"For retire: why the unit no longer holds."}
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
