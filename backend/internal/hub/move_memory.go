package hub

import (
	"context"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/memory"
)

type movableUnit struct {
	ID      string `json:"id"`
	Content string `json:"content"`
	Deleted bool   `json:"deleted"`
}

// movableGroup are memories that can only move together, because they replaced each
// other.
type movableGroup struct {
	Scope string `json:"scope"`
	// Units are those that nothing replaced.
	Units []movableUnit `json:"units"`
	// Shared says that words from other sessions are among the sources.
	Shared bool `json:"shared"`
}

// movableMemories finds what was written from a session into the memory of a
// project.
func (h *Hub) movableMemories(ctx context.Context, sessionID string) ([]movableGroup, error) {
	scopes, err := h.memoryScopes(ctx)
	if err != nil {
		return nil, err
	}
	groups := []movableGroup{}
	for _, scope := range scopes {
		if scope == domain.GlobalScope {
			continue
		}
		state, err := h.Memory.Scope(ctx, scope)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, unit := range state.Units {
			ids = append(ids, unit.Unit.ID)
		}
		for _, tombstone := range state.Tombstones {
			ids = append(ids, tombstone.ID)
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			linked := state.Linked(id)
			for _, unit := range linked {
				seen[unit.Unit.ID] = true
			}
			group, from, err := h.movable(ctx, sessionID, scope, linked)
			if err != nil {
				return nil, err
			}
			if from {
				groups = append(groups, group)
			}
		}
	}
	return groups, nil
}

// movable also says whether any of the memories is from the session.
func (h *Hub) movable(ctx context.Context, sessionID, scope string, linked []memory.Linked) (group movableGroup, from bool, err error) {
	group = movableGroup{Scope: scope, Units: []movableUnit{}}
	for _, unit := range linked {
		if unit.SupersededBy == nil {
			group.Units = append(group.Units, movableUnit{unit.Unit.ID, unit.Unit.Content, unit.Deleted})
		}
		for _, source := range unit.Unit.Sources {
			event, err := h.DB.Event(ctx, source.EventID)
			if err != nil {
				return group, false, err
			}
			if event != nil && event.SessionID == sessionID {
				from = true
			} else {
				group.Shared = true
			}
		}
	}
	if len(group.Units) == 0 && len(linked) > 0 {
		// What replaced it was erased.
		last := linked[len(linked)-1]
		group.Units = append(group.Units, movableUnit{last.Unit.ID, last.Unit.Content, last.Deleted})
	}
	return group, from, nil
}

// moveMemories answers with what it has to wait for, or with an empty wait when
// the memories were moved. A project that a node has just made comes here a little
// later than the wish.
func (h *Hub) moveMemories(ctx context.Context, params domain.Object) (any, error) {
	check := &domain.Check{}
	from, to := check.Scope(domain.Field(params, "scope"), "params.scope"), check.Scope(domain.Field(params, "to"), "params.to")
	ids := check.Strings(domain.Field(params, "ids"), "params.ids")
	if check.Err != nil {
		return nil, check.Err
	}
	if to == domain.GlobalScope {
		return nil, domain.Invalid("params.to", "must be a project")
	}
	wait := func(reason string) any { return map[string]any{"wait": reason} }
	project, err := h.DB.Project(ctx, domain.ProjectOfScope(to))
	if err != nil {
		return nil, err
	}
	if project == nil {
		return wait("project"), nil
	}
	idle, err := h.Runner.WhileIdle(func() error { return h.Memory.Move(ctx, from, to, ids) })
	if !idle {
		return wait("runner"), nil
	}
	return wait(""), err
}
