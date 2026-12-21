package harness

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
)

// NewTools returns the node's native harness tools. They are Go tools rather
// than an MCP server: the agent calls them directly, and only the read-only
// memory and session surface is exposed to ordinary sessions.
func NewTools(client *hub.Client) []tools.Tool {
	return []tools.Tool{
		&harnessTool{client: client, name: "memory_search", description: "Search curated PiNest memory (global + optional project scope) by keywords or natural language.", schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Search query."},"project_id":{"type":"string","description":"Optional project id to include alongside global scope."},"limit":{"type":"integer","minimum":1,"maximum":50}},"required":["query"]}`)},
		&harnessTool{client: client, name: "memory_get", description: "Fetch a single PiNest memory unit by id, including its source citations.", schema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"project_id":{"type":"string"}},"required":["id"]}`)},
		&harnessTool{client: client, name: "session_list", description: "List sessions recorded in PiNest Hub across all nodes.", schema: json.RawMessage(`{"type":"object","properties":{"project_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":200}}}`)},
		&harnessTool{client: client, name: "session_search", description: "Search across all recorded session events in PiNest Hub.", schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"project_id":{"type":"string"},"session_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":100}},"required":["query"]}`)},
		&harnessTool{client: client, name: "session_read", description: "Read chronological events from a specific session in PiNest Hub.", schema: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"},"after_event_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":500}},"required":["session_id"]}`)},
		&harnessTool{client: client, name: "session_context", description: "Read the events surrounding one event in its session, in chronological order. Event text is capped at 2000 characters; use event_get for one event's complete text.", schema: json.RawMessage(`{"type":"object","properties":{"event_id":{"type":"string","description":"The event at the center of the window."},"before":{"type":"integer","minimum":0,"maximum":20,"description":"Number of preceding events to include. Defaults to 3."},"after":{"type":"integer","minimum":0,"maximum":20,"description":"Number of following events to include. Defaults to 3."}},"required":["event_id"]}`)},
		&harnessTool{client: client, name: "event_get", description: "Fetch one canonical event by id with its complete payload and extracted text, without truncation.", schema: json.RawMessage(`{"type":"object","properties":{"event_id":{"type":"string"}},"required":["event_id"]}`)},
	}
}

type harnessTool struct {
	client      *hub.Client
	name        string
	description string
	schema      json.RawMessage
}

func (t *harnessTool) Name() string { return t.name }

func (t *harnessTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: t.description, Parameters: t.schema}
}

func (t *harnessTool) Execute(ctx context.Context, raw json.RawMessage, env *tools.Environment) (tools.Result, error) {
	args := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return tools.Result{Text: fmt.Sprintf("Invalid %s arguments: %v", t.name, err), IsError: true}, nil
		}
	}
	result, err := t.client.HarnessTool(ctx, t.name, args, env.ProjectID)
	if err != nil {
		return tools.Result{Text: fmt.Sprintf("%s failed: %v", t.name, err), IsError: true}, nil
	}
	return tools.Result{Text: string(result)}, nil
}
