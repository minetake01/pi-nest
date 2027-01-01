package hub

import (
	"context"
	"sort"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/memory"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

type sourceView struct {
	EventID   string  `json:"event_id"`
	SessionID *string `json:"session_id"`
	Actor     *string `json:"actor"`
	StatedAt  string  `json:"stated_at"`
	Quote     string  `json:"quote"`
}

type unitView struct {
	ID            string       `json:"id"`
	Content       string       `json:"content"`
	EvidenceCount int          `json:"evidence_count"`
	Sources       []sourceView `json:"sources"`
	SupersededBy  *string      `json:"superseded_by"`
	CreatedAt     string       `json:"created_at"`
	EditedAt      string       `json:"edited_at,omitempty"`
	UnitTime      string       `json:"unit_time"`
}

// deletedView has no content for a memory deleted before those were kept, which
// cannot be restored either.
type deletedView struct {
	ID        string  `json:"id"`
	Content   *string `json:"content"`
	Reason    string  `json:"reason"`
	RetiredAt string  `json:"retired_at"`
}

type scopeView struct {
	Scope          string        `json:"scope"`
	Revision       int64         `json:"revision"`
	UpdatedAt      *string       `json:"updated_at"`
	Units          []unitView    `json:"units"`
	Tombstones     []deletedView `json:"tombstones"`
	AppliedPatches int           `json:"applied_patches"`
}

func (h *Hub) memoryScopes(ctx context.Context) ([]string, error) {
	projects, err := h.DB.Projects(ctx)
	if err != nil {
		return nil, err
	}
	scopes := []string{}
	for _, project := range projects {
		scopes = append(scopes, domain.ProjectScope(project.ProjectID))
	}
	sort.Strings(scopes)
	return append([]string{domain.GlobalScope}, scopes...), nil
}

func (h *Hub) getMemory(c *serve.Call) error {
	ctx := c.Context()
	scopes, err := h.memoryScopes(ctx)
	if err != nil {
		return err
	}
	views := make([]scopeView, 0, len(scopes))
	for _, scope := range scopes {
		state, err := h.Memory.Scope(ctx, scope)
		if err != nil {
			return err
		}
		view := scopeView{Scope: scope, Revision: state.Revision, Units: []unitView{}, Tombstones: []deletedView{}, AppliedPatches: len(state.History)}
		for _, tombstone := range state.Tombstones {
			deleted := deletedView{ID: tombstone.ID, Reason: tombstone.Reason, RetiredAt: tombstone.RetiredAt}
			if tombstone.Unit != nil {
				deleted.Content = &tombstone.Unit.Unit.Content
			}
			view.Tombstones = append(view.Tombstones, deleted)
		}
		if state.UpdatedAt != "" {
			view.UpdatedAt = &state.UpdatedAt
		}
		for _, stored := range state.Units {
			unit := unitView{
				ID: stored.Unit.ID, Content: stored.Unit.Content, EvidenceCount: len(stored.Unit.Sources), Sources: []sourceView{},
				SupersededBy: stored.SupersededBy, CreatedAt: stored.CreatedAt, EditedAt: stored.EditedAt, UnitTime: stored.UnitTime,
			}
			for _, source := range stored.Unit.Sources {
				shown := sourceView{EventID: source.EventID, StatedAt: source.StatedAt, Quote: source.Quote}
				event, err := h.DB.Event(ctx, source.EventID)
				if err != nil {
					return err
				}
				if event != nil {
					shown.SessionID, shown.Actor = &event.SessionID, &event.Actor
				}
				unit.Sources = append(unit.Sources, shown)
			}
			view.Units = append(view.Units, unit)
		}
		views = append(views, view)
	}
	return c.Send(200, map[string]any{"scopes": views})
}

func (h *Hub) getMemoryRuns(c *serve.Call) error {
	limit, err := c.Limit(500)
	if err != nil {
		return err
	}
	if limit == 0 {
		limit = 100
	}
	runs, err := h.DB.MemoryRuns(c.Context(), limit)
	if err != nil {
		return err
	}
	return c.Send(200, map[string]any{"runs": runs})
}

type changeView struct {
	Scope string `json:"scope"`
	memory.AppliedPatch
}

// getMemoryChanges reads what a run changed from the memory history, which
// already owns it; the run's own record does not repeat it.
func (h *Hub) getMemoryChanges(c *serve.Call) error {
	ctx, id := c.Context(), c.PathValue("id")
	run, err := h.DB.MemoryRun(ctx, id)
	if err != nil {
		return err
	}
	if run == nil {
		return domain.HTTPError(404, "run_not_found", "Memory run does not exist")
	}
	scopes, err := h.memoryScopes(ctx)
	if err != nil {
		return err
	}
	changes := []changeView{}
	for _, scope := range scopes {
		state, err := h.Memory.Scope(ctx, scope)
		if err != nil {
			return err
		}
		for _, patch := range state.History {
			if patch.RunID == id {
				changes = append(changes, changeView{Scope: scope, AppliedPatch: patch})
			}
		}
	}
	return c.Send(200, map[string]any{"changes": changes})
}

// handleMemory answers what the user does to a memory in the GUI. Only a GUI
// reaches it: agents and external tools read memory, and the Memory Runner
// writes it inside this process.
func (h *Hub) handleMemory(ctx context.Context, method string, params domain.Object) (result any, ok bool, err error) {
	operation, ok := strings.CutPrefix(method, "memory.")
	if !ok {
		return nil, false, nil
	}
	switch operation {
	case "movable":
		check := &domain.Check{}
		sessionID := check.String(domain.Field(params, "session_id"), "params.session_id")
		if check.Err != nil {
			return nil, true, check.Err
		}
		groups, err := h.movableMemories(ctx, sessionID)
		return map[string]any{"groups": groups}, true, err
	case "move":
		result, err := h.moveMemories(ctx, params)
		return result, true, err
	}
	check := &domain.Check{}
	scope, id := check.Scope(domain.Field(params, "scope"), "params.scope"), check.String(domain.Field(params, "id"), "params.id")
	content := ""
	if operation == "edit" {
		content = check.String(domain.Field(params, "content"), "params.content")
	}
	if check.Err != nil {
		return nil, true, check.Err
	}
	switch operation {
	case "edit":
		err = h.Memory.Edit(ctx, scope, id, content)
	case "delete":
		err = h.Memory.Delete(ctx, scope, id)
	case "restore":
		err = h.Memory.Restore(ctx, scope, id)
	case "erase":
		// The memory goes last: while it is there, a failed erasure can be repeated.
		var traces []string
		if traces, err = h.Memory.Traces(ctx, scope, id); err == nil {
			if err = h.Runner.Forget(ctx, traces); err == nil {
				err = h.Memory.Erase(ctx, scope, id)
			}
		}
	default:
		return nil, false, nil
	}
	return map[string]any{"ok": true}, true, err
}
