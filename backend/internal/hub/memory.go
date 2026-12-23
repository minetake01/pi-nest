package hub

import (
	"context"
	"sort"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/memory"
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
	UnitTime      string       `json:"unit_time"`
}

type scopeView struct {
	Scope          string             `json:"scope"`
	Revision       int64              `json:"revision"`
	UpdatedAt      *string            `json:"updated_at"`
	Units          []unitView         `json:"units"`
	Tombstones     []memory.Tombstone `json:"tombstones"`
	AppliedPatches int                `json:"applied_patches"`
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

func (h *Hub) getMemory(c *call) error {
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
		view := scopeView{Scope: scope, Revision: state.Revision, Units: []unitView{}, Tombstones: state.Tombstones, AppliedPatches: len(state.History)}
		if state.UpdatedAt != "" {
			view.UpdatedAt = &state.UpdatedAt
		}
		for _, stored := range state.Units {
			unit := unitView{
				ID: stored.Unit.ID, Content: stored.Unit.Content, EvidenceCount: len(stored.Unit.Sources), Sources: []sourceView{},
				SupersededBy: stored.SupersededBy, CreatedAt: stored.CreatedAt, UnitTime: stored.UnitTime,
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
	return c.send(200, map[string]any{"scopes": views})
}

func (h *Hub) getMemoryRuns(c *call) error {
	limit, err := c.limit(500)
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
	return c.send(200, map[string]any{"runs": runs})
}

type changeView struct {
	Scope string `json:"scope"`
	memory.AppliedPatch
}

// getMemoryChanges reads what a run changed from the memory history, which
// already owns it; the run's own record does not repeat it.
func (h *Hub) getMemoryChanges(c *call) error {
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
	return c.send(200, map[string]any{"changes": changes})
}
