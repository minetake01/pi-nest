package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/harness"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

type eventSummary struct {
	EventID   string  `json:"event_id"`
	Seq       int64   `json:"seq"`
	SessionID string  `json:"session_id"`
	Ts        string  `json:"ts"`
	Actor     string  `json:"actor"`
	Kind      string  `json:"kind"`
	ProjectID *string `json:"project_id"`
	Text      string  `json:"text"`
}

func summarize(events []domain.Event) []eventSummary {
	summaries := make([]eventSummary, 0, len(events))
	for _, event := range events {
		text := []rune(event.Text())
		summaries = append(summaries, eventSummary{
			EventID: event.EventID, Seq: event.Seq, SessionID: event.SessionID, Ts: event.Ts, Actor: event.Actor,
			Kind: event.Kind, ProjectID: event.Meta.ProjectID, Text: string(text[:min(len(text), 2000)]),
		})
	}
	return summaries
}

func badArgument(message string) error {
	return domain.HTTPError(400, "invalid_request", message)
}

type toolArgs struct {
	domain.Object
	err error
}

func (a *toolArgs) required(name string) string {
	value, _ := a.Object[name].(string)
	if value == "" && a.err == nil {
		a.err = badArgument(name + " is required")
	}
	return value
}

func (a *toolArgs) optional(name string) *string {
	if value, ok := a.Object[name].(string); ok && value != "" {
		return &value
	}
	return nil
}

func (a *toolArgs) integer(name string, fallback, minimum, maximum int) int {
	value, ok := a.Object[name]
	if !ok {
		return fallback
	}
	number, ok := value.(json.Number)
	if ok {
		if result, err := number.Int64(); err == nil && result >= int64(minimum) && result <= int64(maximum) {
			return int(result)
		}
	}
	if a.err == nil {
		a.err = badArgument(fmt.Sprintf("%s must be an integer between %d and %d", name, minimum, maximum))
	}
	return fallback
}

// Tools answers the read-only harness tools from the Hub's own data.
type Tools struct{ hub *Hub }

func (h *Hub) Tools() Tools { return Tools{hub: h} }

// wireArgs reads numbers the way the wire does; the agent decodes them as floats.
func wireArgs(args map[string]any) (domain.Object, error) {
	data, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	decoded, err := domain.Decode(data)
	object, _ := decoded.(domain.Object)
	return object, err
}

func (t Tools) HarnessTool(ctx context.Context, name string, args map[string]any, projectID *string) (json.RawMessage, error) {
	object, err := wireArgs(args)
	if err != nil {
		return nil, err
	}
	result, err := t.hub.readTool(ctx, projectID, name, object)
	if err != nil {
		return nil, err
	}
	return domain.Marshal(result)
}

// RunnerTool serves the Memory Runner inside this process only.
func (t Tools) RunnerTool(ctx context.Context, runID, name string, args map[string]any) (json.RawMessage, error) {
	object, err := wireArgs(args)
	if err != nil {
		return nil, err
	}
	var result any
	switch name {
	case "events_after":
		result, err = t.eventsAfter(ctx, object)
	case "memory_apply_patch":
		result, err = t.applyPatch(ctx, runID, object)
	default:
		err = badArgument("Unknown Memory Runner tool: " + name)
	}
	if err != nil {
		return nil, err
	}
	return domain.Marshal(result)
}

func (t Tools) eventsAfter(ctx context.Context, object domain.Object) (any, error) {
	check := &domain.Check{}
	after := check.Count(domain.Field(object, "after_seq"), "after_seq")
	query := hubdb.EventQuery{AfterSeq: &after}
	if kinds := domain.Field(object, "kinds"); !domain.IsMissing(kinds) {
		for _, kind := range check.Array(kinds, "kinds") {
			query.Kinds = append(query.Kinds, check.Enum(kind, "kinds", domain.EventKinds))
		}
	}
	parsed := &toolArgs{Object: object, err: check.Err}
	query.ProjectID = parsed.optional("project_id")
	query.Limit = parsed.integer("limit", 200, 1, 500)
	if parsed.err != nil {
		return nil, parsed.err
	}
	events, err := t.hub.DB.ReadEvents(ctx, query)
	return map[string]any{"events": summarize(events)}, err
}

func (t Tools) applyPatch(ctx context.Context, runID string, object domain.Object) (any, error) {
	patch, err := domain.ParsePatch(object, "arguments")
	if err != nil {
		return nil, err
	}
	patch.RunID = runID
	scopes, err := t.hub.memoryScopes(ctx)
	if err != nil {
		return nil, err
	}
	return t.hub.Memory.Apply(ctx, patch, scopes)
}

func (h *Hub) readTool(ctx context.Context, project *string, name string, object domain.Object) (any, error) {
	args := &toolArgs{Object: object}
	if named := args.optional("project_id"); named != nil {
		project = named
	}
	scopes := []string{domain.GlobalScope}
	if project != nil {
		scopes = domain.ScopesForProject(*project)
	}
	switch name {
	case "memory_search":
		query, limit := args.required("query"), args.integer("limit", 10, 1, 50)
		if args.err != nil {
			return nil, args.err
		}
		units, err := h.Memory.Search(ctx, scopes, query, limit)
		return map[string]any{"scopes": scopes, "units": units}, err
	case "memory_get":
		id := args.required("id")
		if args.err != nil {
			return nil, args.err
		}
		unit, err := h.Memory.Unit(ctx, scopes, id)
		return map[string]any{"unit": unit}, err
	case "event_get":
		id := args.required("event_id")
		if args.err != nil {
			return nil, args.err
		}
		event, err := h.DB.Event(ctx, id)
		if err != nil || event == nil {
			return map[string]any{"event": nil}, err
		}
		return map[string]any{"event": struct {
			domain.Event
			Text string `json:"text"`
		}{*event, event.Text()}}, nil
	case "session_context":
		id, before, after := args.required("event_id"), args.integer("before", 3, 0, 20), args.integer("after", 3, 0, 20)
		if args.err != nil {
			return nil, args.err
		}
		return h.eventWindow(ctx, id, before, after)
	case "session_list":
		limit := args.integer("limit", 30, 1, 200)
		if args.err != nil {
			return nil, args.err
		}
		sessions, err := h.sessions(ctx, sessionQuery{project: project, hasProject: project != nil, limit: limit})
		return map[string]any{"sessions": sessions}, err
	case "session_search":
		query, limit := args.required("query"), args.integer("limit", 20, 1, 100)
		if args.err != nil {
			return nil, args.err
		}
		events, err := h.DB.SearchEvents(ctx, hubdb.SearchQuery{Query: query, ProjectID: project, SessionID: args.optional("session_id"), Limit: limit})
		return map[string]any{"events": summarize(events)}, err
	case "session_read":
		session, limit := args.required("session_id"), args.integer("limit", 100, 1, 500)
		if args.err != nil {
			return nil, args.err
		}
		events, err := h.DB.ReadEvents(ctx, hubdb.EventQuery{SessionID: &session, AfterEventID: args.optional("after_event_id"), Limit: limit})
		return map[string]any{"events": summarize(events)}, err
	default:
		return nil, badArgument("Unknown harness read tool: " + name)
	}
}

func (h *Hub) eventWindow(ctx context.Context, id string, before, after int) (any, error) {
	target, err := h.DB.Event(ctx, id)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, badArgument("Event not found: " + id)
	}
	window := []domain.Event{*target}
	if before > 0 {
		events, err := h.DB.ReadEvents(ctx, hubdb.EventQuery{SessionID: &target.SessionID, BeforeSeq: &target.Seq, Limit: before})
		if err != nil {
			return nil, err
		}
		window = append(events, window...)
	}
	if after > 0 {
		events, err := h.DB.ReadEvents(ctx, hubdb.EventQuery{SessionID: &target.SessionID, AfterSeq: &target.Seq, Limit: after})
		if err != nil {
			return nil, err
		}
		window = append(window, events...)
	}
	return map[string]any{"event_id": target.EventID, "session_id": target.SessionID, "events": summarize(window)}, nil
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
			"serverInfo":      map[string]any{"name": "pi-nest-hub-mcp", "version": Version},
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
