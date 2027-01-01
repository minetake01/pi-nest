package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/harness"
	"github.com/minetake01/pod-harness/backend/internal/memory"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/record"
	"github.com/minetake01/pod-harness/backend/internal/serve"
	"github.com/minetake01/pod-harness/backend/internal/version"
)

// foundMemory is a memory as an agent reads it.
type foundMemory struct {
	ID           string            `json:"id"`
	Scope        string            `json:"scope"`
	Content      string            `json:"content"`
	StatedAt     string            `json:"stated_at"`
	EditedByUser bool              `json:"edited_by_user,omitempty"`
	Sources      []domain.Evidence `json:"sources,omitempty"`
}

func found(unit memory.StoredUnit) foundMemory {
	return foundMemory{ID: unit.Unit.ID, Scope: unit.Unit.Scope, Content: unit.Unit.Content, StatedAt: unit.Stated(), EditedByUser: unit.EditedAt != ""}
}

// memoryWrittenInSession says whether a memory was written from messages of
// that session: what the session itself brought up need not be told to it again.
func (h *Hub) memoryWrittenInSession(ctx context.Context, unit memory.StoredUnit, sessionID string) (bool, error) {
	for _, source := range unit.Unit.Sources {
		event, err := h.DB.Event(ctx, source.EventID)
		if err != nil {
			return false, err
		}
		if event != nil && event.SessionID == sessionID {
			return true, nil
		}
	}
	return false, nil
}

type memoryQuery struct {
	project *string
	text    string
	limit   int
	// exclude leaves out what was written from the messages of that session.
	exclude *string
}

func scopesOf(project *string) []string {
	if project == nil {
		return []string{domain.GlobalScope}
	}
	return domain.ScopesForProject(*project)
}

func (h *Hub) findMemory(ctx context.Context, query memoryQuery) (map[string]any, error) {
	var keep func(memory.StoredUnit) (bool, error)
	if query.exclude != nil {
		keep = func(unit memory.StoredUnit) (bool, error) {
			written, err := h.memoryWrittenInSession(ctx, unit, *query.exclude)
			return !written, err
		}
	}
	scopes := scopesOf(query.project)
	matches, err := h.Memory.Search(ctx, scopes, query.text, query.limit, keep)
	units := []foundMemory{}
	for _, match := range matches {
		units = append(units, found(match))
	}
	return map[string]any{"scopes": scopes, "units": units}, err
}

const maxFoundMemories = 50

// searchMemory is for the Session Monitor, which knows the session it is in.
func (h *Hub) searchMemory(c *serve.Call) error {
	query := memoryQuery{text: c.Query("q")}
	var failures [3]error
	query.project, failures[0] = c.Text("project_id")
	query.exclude, failures[1] = c.Text("exclude_session_id")
	query.limit, failures[2] = c.Limit(maxFoundMemories)
	if err := errors.Join(failures[:]...); err != nil {
		return err
	}
	if query.text == "" || query.limit == 0 {
		return serve.BadQuery("q and limit are required")
	}
	result, err := h.findMemory(c.Context(), query)
	if err != nil {
		return err
	}
	return c.Send(200, result)
}

// readTool runs one of the harness tools.
func (h *Hub) readTool(ctx context.Context, project *string, name string, object domain.Object) (any, error) {
	args := record.NewArgs(object, project)
	if result, ok, err := h.record.Tool(ctx, name, args); ok {
		return result, err
	}
	switch name {
	case "memory_search":
		text, limit := args.Required("query"), args.Integer("limit", 10, 1, maxFoundMemories)
		if args.Err != nil {
			return nil, args.Err
		}
		result, err := h.findMemory(ctx, memoryQuery{project: args.Project, text: text, limit: limit})
		if units, _ := result["units"].([]foundMemory); len(units) > 0 {
			result["note"] = "stated_at is when the user said it. A wish may have been carried out since: check the current state before you rely on it."
		}
		return result, err
	case "memory_get":
		id := args.Required("id")
		if args.Err != nil {
			return nil, args.Err
		}
		stored, err := h.Memory.Unit(ctx, scopesOf(args.Project), id)
		if err != nil || stored == nil {
			return map[string]any{"unit": nil}, err
		}
		unit := found(*stored)
		unit.Sources = stored.Unit.Sources
		result := map[string]any{"unit": unit}
		if unit.EditedByUser {
			result["note"] = "The user corrected the content after it was written from the quotes. Where they differ, the content counts."
		}
		return result, nil
	}
	return nil, record.BadArgument("Unknown harness read tool: " + name)
}

// mcp answers the Streamable HTTP MCP requests of external clients. A nil
// payload means there is nothing to say.
func (h *Hub) mcp(ctx context.Context, body any, project *string) (int, any) {
	request, ok := body.(domain.Object)
	if !ok {
		return 400, map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": domain.RPCInvalidRequest, "message": "Invalid JSON-RPC request"}}
	}
	answer := func(key string, value any) (int, any) {
		return 200, map[string]any{"jsonrpc": "2.0", "id": request["id"], key: value}
	}
	method, _ := request["method"].(string)
	switch method {
	case "notifications/initialized":
		return 202, nil
	case "initialize":
		return answer("result", map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "pod-harness-hub-mcp", "version": version.Version},
		})
	case "tools/list":
		tools := make([]map[string]any, 0, len(harness.Definitions))
		for _, tool := range harness.Definitions {
			tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "inputSchema": tool.Parameters})
		}
		return answer("result", map[string]any{"tools": tools})
	case "tools/call":
		params, _ := request["params"].(domain.Object)
		name, _ := params["name"].(string)
		args, _ := params["arguments"].(domain.Object)
		text, failed := h.callTool(ctx, project, name, args)
		result := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
		if failed {
			result["isError"] = true
		}
		return answer("result", result)
	default:
		return answer("error", map[string]any{"code": domain.RPCMethodNotFound, "message": "Method not found: " + method})
	}
}

func (h *Hub) callTool(ctx context.Context, project *string, name string, args domain.Object) (text string, failed bool) {
	if !slices.ContainsFunc(harness.Definitions, func(tool model.ToolDefinition) bool { return tool.Name == name }) {
		return "Unknown MCP tool: " + name, true
	}
	result, err := h.readTool(ctx, project, name, args)
	if err == nil {
		var data []byte
		if data, err = domain.Marshal(result); err == nil {
			var indented bytes.Buffer
			if err = json.Indent(&indented, data, "", "  "); err == nil {
				return indented.String(), false
			}
		}
	}
	var failure *domain.Error
	if errors.As(err, &failure) {
		return failure.Message, true
	}
	h.log("MCP tool %s failed: %v", name, err)
	return "Internal server error", true
}
