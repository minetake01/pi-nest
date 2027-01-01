package record

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

// Routes are read-only.
func (r *Record) Routes() serve.Routes {
	return serve.Routes{
		"/api/events":                 {"GET": {Roles: serve.Anyone, Handle: r.getEvents}},
		"/api/events/search":          {"GET": {Roles: serve.Anyone, Handle: r.searchEvents}},
		"/api/events/{id}":            {"GET": {Roles: serve.Anyone, Handle: r.getEvent}},
		"/api/sessions":               {"GET": {Roles: serve.Anyone, Handle: r.getSessions}},
		"/api/sessions/{id}/activity": {"GET": {Roles: serve.Anyone, Handle: r.getActivity}},
		"/api/projects":               {"GET": {Roles: serve.Anyone, Handle: r.getProjects}},
		"/api/snapshots/{digest}":     {"GET": {Roles: serve.Anyone, Handle: r.getSnapshot}},
	}
}

func (r *Record) getEvents(c *serve.Call) error {
	var query recorddb.EventQuery
	var failures [9]error
	query.SessionID, failures[0] = c.Text("session_id")
	query.ProjectID, failures[1] = c.Text("project_id")
	query.AfterEventID, failures[2] = c.Text("after_event_id")
	query.AfterSeq, failures[3] = c.Seq("after_seq")
	query.BeforeSeq, failures[4] = c.Seq("before_seq")
	query.Kinds, failures[5] = c.List("kind", domain.EventKinds)
	query.Actors, failures[6] = c.List("actor", domain.Actors)
	query.Limit, failures[7] = c.Limit(5000)
	query.BeforeEventID, failures[8] = c.Text("before_event_id")
	if err := errors.Join(failures[:]...); err != nil {
		return err
	}
	if query.SessionID != nil {
		if err := r.ensure(c.Context(), *query.SessionID); err != nil {
			return err
		}
	}
	events, err := r.DB.ReadEvents(c.Context(), query)
	if err != nil {
		return err
	}
	return c.Send(200, map[string]any{"events": events})
}

func (r *Record) searchEvents(c *serve.Call) error {
	query := recorddb.SearchQuery{Query: c.Query("q")}
	if strings.TrimSpace(query.Query) == "" {
		return serve.BadQuery("q is required")
	}
	var failures [3]error
	query.SessionID, failures[0] = c.Text("session_id")
	query.ProjectID, failures[1] = c.Text("project_id")
	query.Limit, failures[2] = c.Limit(500)
	if err := errors.Join(failures[:]...); err != nil {
		return err
	}
	matches, err := r.DB.SearchEvents(c.Context(), query)
	if err != nil {
		return err
	}
	return c.Send(200, map[string]any{"events": matches})
}

func (r *Record) getEvent(c *serve.Call) error {
	event, err := r.DB.Event(c.Context(), c.PathValue("id"))
	if err != nil {
		return err
	}
	if event == nil {
		return domain.HTTPError(404, "event_not_found", "この発言や操作の記録はありません")
	}
	return c.Send(200, map[string]any{"event": event})
}

func (r *Record) getSessions(c *serve.Call) error {
	project, err := c.Text("project_id")
	if err != nil {
		return err
	}
	status, err := c.Text("status")
	if err != nil {
		return err
	}
	query := sessionQuery{project: project, hasProject: project != nil}
	if status != nil {
		if query.status = *status; !slices.Contains(domain.SessionStatuses, query.status) {
			return serve.BadQuery("status must be one of %s", strings.Join(domain.SessionStatuses, ", "))
		}
	}
	if query.limit, err = c.Limit(maxSessionLimit); err != nil {
		return err
	}
	sessions, err := r.sessions(c.Context(), query)
	if err != nil {
		return err
	}
	return c.Send(200, map[string]any{"sessions": sessions})
}

func (r *Record) getActivity(c *serve.Call) error {
	if err := r.ensure(c.Context(), c.PathValue("id")); err != nil {
		return err
	}
	activity, err := r.DB.SessionActivity(c.Context(), c.PathValue("id"))
	if err != nil {
		return err
	}
	return c.Send(200, map[string]any{"activity": activity})
}

func (r *Record) getProjects(c *serve.Call) error {
	projects, err := r.DB.Projects(c.Context())
	if err != nil {
		return err
	}
	return c.Send(200, map[string]any{"projects": projects})
}

func (r *Record) getSnapshot(c *serve.Call) error {
	name, err := Digest(c)
	if err != nil {
		return err
	}
	data, err := r.Snapshot(c.Context(), name)
	if err != nil {
		return err
	}
	// It claims nothing about the bytes: a snapshot is the JSON of a part of a
	// model's context or an image, and whatever refers to it says which.
	return c.SendBytes("application/octet-stream", data)
}

// Digest reads which object of a content-addressed store the address names.
func Digest(c *serve.Call) (string, error) {
	name := c.PathValue("digest")
	if !digest.Valid(name) {
		return "", domain.HTTPError(404, "not_found", "Route not found")
	}
	return name, nil
}

// Session tools read the record for agents and external programs.

type eventSummary struct {
	EventID   string  `json:"event_id"`
	Seq       int64   `json:"seq"`
	SessionID string  `json:"session_id"`
	Ts        string  `json:"ts"`
	Actor     string  `json:"actor"`
	Kind      string  `json:"kind"`
	ProjectID *string `json:"project_id"`
	Text      string  `json:"text"`
	// CutCharacters is how much of the text is missing at its end.
	CutCharacters int `json:"cut_characters,omitempty"`
	// Match is where a search found what it looked for: the text may be cut before
	// that, and does not have the whole input of a call.
	Match string `json:"match,omitempty"`
}

// maxSummaryText is how many characters of an event's text a summary holds.
const maxSummaryText = 2000

// summarize answers with the events. When it had to cut a text, the answer says
// how to get the whole.
func summarize(events []domain.Event) map[string]any {
	matches := make([]recorddb.Match, len(events))
	for index, event := range events {
		matches[index].Event = event
	}
	return summarizeMatches(matches)
}

func summarizeMatches(matches []recorddb.Match) map[string]any {
	result := map[string]any{}
	summaries := make([]eventSummary, 0, len(matches))
	for _, event := range matches {
		text := []rune(event.Text())
		shown := min(len(text), maxSummaryText)
		if shown < len(text) {
			result["note"] = "Where cut_characters is set, the end of the text is missing. event_get returns the complete text."
		}
		summaries = append(summaries, eventSummary{
			EventID: event.EventID, Seq: event.Seq, SessionID: event.SessionID, Ts: event.Ts, Actor: event.Actor,
			Kind: event.Kind, ProjectID: event.Meta.ProjectID, Text: string(text[:shown]), CutCharacters: len(text) - shown, Match: event.Excerpt,
		})
	}
	result["events"] = summaries
	return result
}

// Tool runs one of the tools that read sessions. ok is false for another tool.
func (r *Record) Tool(ctx context.Context, name string, args *Args) (result any, ok bool, err error) {
	switch name {
	case "event_get":
		result, err = r.eventTool(ctx, args)
	case "session_context":
		result, err = r.contextTool(ctx, args)
	case "session_list":
		result, err = r.listTool(ctx, args)
	case "session_search":
		result, err = r.searchTool(ctx, args)
	case "session_read":
		result, err = r.readTool(ctx, args)
	default:
		return nil, false, nil
	}
	return result, true, err
}

func (r *Record) eventTool(ctx context.Context, args *Args) (any, error) {
	id := args.Required("event_id")
	if args.Err != nil {
		return nil, args.Err
	}
	event, err := r.DB.Event(ctx, id)
	if err != nil || event == nil {
		return map[string]any{"event": nil}, err
	}
	return map[string]any{"event": struct {
		domain.Event
		Text string `json:"text"`
	}{*event, event.Text()}}, nil
}

func (r *Record) listTool(ctx context.Context, args *Args) (any, error) {
	limit := args.Integer("limit", 30, 1, 200)
	if args.Err != nil {
		return nil, args.Err
	}
	sessions, err := r.sessions(ctx, sessionQuery{project: args.Project, hasProject: args.Project != nil, limit: limit})
	return map[string]any{"sessions": sessions}, err
}

func (r *Record) searchTool(ctx context.Context, args *Args) (any, error) {
	query, limit := args.Required("query"), args.Integer("limit", 20, 1, 100)
	if args.Err != nil {
		return nil, args.Err
	}
	matches, err := r.DB.SearchEvents(ctx, recorddb.SearchQuery{Query: query, ProjectID: args.Project, SessionID: args.Optional("session_id"), Limit: limit})
	return summarizeMatches(matches), err
}

func (r *Record) readTool(ctx context.Context, args *Args) (any, error) {
	session, limit := args.Required("session_id"), args.Integer("limit", 100, 1, 500)
	if args.Err != nil {
		return nil, args.Err
	}
	events, err := r.DB.ReadEvents(ctx, recorddb.EventQuery{SessionID: &session, AfterEventID: args.Optional("after_event_id"), Limit: limit})
	return summarize(events), err
}

func (r *Record) contextTool(ctx context.Context, args *Args) (any, error) {
	id, before, after := args.Required("event_id"), args.Integer("before", 3, 0, 20), args.Integer("after", 3, 0, 20)
	if args.Err != nil {
		return nil, args.Err
	}
	target, err := r.DB.Event(ctx, id)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, BadArgument("Event not found: " + id)
	}
	window := []domain.Event{*target}
	if before > 0 {
		events, err := r.DB.ReadEvents(ctx, recorddb.EventQuery{SessionID: &target.SessionID, BeforeSeq: &target.Seq, Limit: before})
		if err != nil {
			return nil, err
		}
		window = append(events, window...)
	}
	if after > 0 {
		events, err := r.DB.ReadEvents(ctx, recorddb.EventQuery{SessionID: &target.SessionID, AfterSeq: &target.Seq, Limit: after})
		if err != nil {
			return nil, err
		}
		window = append(window, events...)
	}
	result := summarize(window)
	result["event_id"], result["session_id"] = target.EventID, target.SessionID
	return result, nil
}
