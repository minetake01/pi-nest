// Package harness defines the read-only memory and session tools once, for the
// agents that call them natively and for the Hub's MCP endpoint.
package harness

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// Caller answers a tool from the Hub's data: over HTTP on a node, directly
// inside the Hub.
type Caller interface {
	HarnessTool(ctx context.Context, name string, args map[string]any, projectID *string) (json.RawMessage, error)
}

var Definitions = []model.ToolDefinition{
	{Name: "memory_search", Description: "Search curated PiNest memory (global + optional project scope) by keywords or natural language.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Search query."},"project_id":{"type":"string","description":"Optional project id to include alongside global scope."},"limit":{"type":"integer","minimum":1,"maximum":50}},"required":["query"]}`)},
	{Name: "memory_get", Description: "Fetch a single PiNest memory unit by id, including its source citations.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"project_id":{"type":"string"}},"required":["id"]}`)},
	{Name: "session_list", Description: "List sessions recorded in PiNest Hub across all nodes.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"project_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":200}}}`)},
	{Name: "session_search", Description: "Search across all recorded session events in PiNest Hub.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"project_id":{"type":"string"},"session_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100}},"required":["query"]}`)},
	{Name: "session_read", Description: "Read chronological events from a specific session in PiNest Hub.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"},"after_event_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":500}},"required":["session_id"]}`)},
	{Name: "session_context", Description: "Read the events surrounding one event in its session, in chronological order. Event text is capped at 2000 characters; use event_get for one event's complete text.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"event_id":{"type":"string","description":"The event at the center of the window."},"before":{"type":"integer","minimum":0,"maximum":20,"description":"Number of preceding events to include. Defaults to 3."},"after":{"type":"integer","minimum":0,"maximum":20,"description":"Number of following events to include. Defaults to 3."}},"required":["event_id"]}`)},
	{Name: "event_get", Description: "Fetch one canonical event by id with its complete payload and extracted text, without truncation.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"event_id":{"type":"string"}},"required":["event_id"]}`)},
}

func NewTools(caller Caller) []tools.Tool {
	result := make([]tools.Tool, 0, len(Definitions))
	for _, definition := range Definitions {
		result = append(result, &harnessTool{caller: caller, definition: definition})
	}
	return result
}

type harnessTool struct {
	caller     Caller
	definition model.ToolDefinition
}

func (t *harnessTool) Name() string { return t.definition.Name }

func (t *harnessTool) Definition() model.ToolDefinition { return t.definition }

func (t *harnessTool) Execute(ctx context.Context, raw json.RawMessage, env *tools.Environment) (tools.Result, error) {
	args := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return tools.Result{Text: fmt.Sprintf("Invalid %s arguments: %v", t.Name(), err), IsError: true}, nil
		}
	}
	result, err := t.caller.HarnessTool(ctx, t.Name(), args, env.ProjectID)
	if err != nil {
		return tools.Result{Text: fmt.Sprintf("%s failed: %v", t.Name(), err), IsError: true}, nil
	}
	return tools.Result{Text: string(result)}, nil
}
