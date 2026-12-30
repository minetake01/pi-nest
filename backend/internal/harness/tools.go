// Package harness defines the read-only memory and session tools once, for the
// agents that call them natively and for the Hub's MCP endpoint.
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// Caller answers a tool from the Hub's data.
type Caller interface {
	HarnessTool(ctx context.Context, name string, args map[string]any, projectID *string) (json.RawMessage, error)
}

var Definitions = []model.ToolDefinition{
	{Name: "memory_search", Description: "Search memory: what the user told about their products in earlier sessions - wishes, decisions and their reasons, the meaning of terms. Use it when the task may depend on something said before this conversation. Covers global memory and one project's memory, best match first. stated_at is when the user said it: a wish may have been carried out since, so check the current state before relying on it.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Keywords. A memory that shares any of them can match."},"project_id":{"type":"string","description":"The project whose memory to include. Defaults to the current project; without one, only global memory is searched."},"limit":{"type":"integer","minimum":1,"maximum":50,"description":"Defaults to 10."}},"required":["query"]}`)},
	{Name: "memory_get", Description: "Fetch one memory by its id, with the quotes it was written from. The unit is null when no current memory has that id. When edited_by_user is true, the user corrected the content afterwards: it counts, not the quotes. To see a quote in its conversation, pass its event_id to session_context.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"project_id":{"type":"string","description":"The project the memory belongs to, if not the current one."}},"required":["id"]}`)},
	{Name: "session_list", Description: "List past and running agent sessions from all of the user's machines, most recently updated first.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"project_id":{"type":"string","description":"List this project's sessions. Defaults to the current project; without one, all sessions are listed."},"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Defaults to 30."}}}`)},
	{Name: "session_search", Description: "Find events in recorded sessions (messages, thoughts, tool calls and results) that contain an exact piece of text, newest first. Event text is capped at 2000 characters; use session_context to see what surrounds a match and event_get for its complete text.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"One literal piece of text, not a list of keywords: a short, distinctive word or phrase without quotation marks, backslashes or line breaks."},"project_id":{"type":"string","description":"Search this project's sessions. Defaults to the current project; without one, all sessions are searched."},"session_id":{"type":"string","description":"Search only this session."},"limit":{"type":"integer","minimum":1,"maximum":100,"description":"Defaults to 20."}},"required":["query"]}`)},
	{Name: "session_read", Description: "Read one session's events from its beginning, oldest first. Event text is capped at 2000 characters; use event_get for one event's complete text.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"},"after_event_id":{"type":"string","description":"Continue after this event: pass the last event_id you received."},"limit":{"type":"integer","minimum":1,"maximum":500,"description":"Defaults to 100."}},"required":["session_id"]}`)},
	{Name: "session_context", Description: "Read the events surrounding one event in its session, in chronological order. Event text is capped at 2000 characters; use event_get for one event's complete text.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"event_id":{"type":"string","description":"The event at the center of the window."},"before":{"type":"integer","minimum":0,"maximum":20,"description":"Number of preceding events to include. Defaults to 3."},"after":{"type":"integer","minimum":0,"maximum":20,"description":"Number of following events to include. Defaults to 3."}},"required":["event_id"]}`)},
	{Name: "event_get", Description: "Fetch one session event by id with its complete text and data. The event is null when the id does not exist.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"event_id":{"type":"string"}},"required":["event_id"]}`)},
}

// Has says whether the tool is one of these.
func Has(name string) bool {
	return slices.ContainsFunc(Definitions, func(definition model.ToolDefinition) bool { return definition.Name == name })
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
