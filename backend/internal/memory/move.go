package memory

import (
	"context"
	"fmt"
	"slices"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

// Linked is a memory in a group of those that replaced each other.
type Linked struct {
	StoredUnit
	Deleted bool
}

// Linked returns the memory with that id and all that it is tied to by having
// replaced each other, in use or not. It is empty for an unknown id.
func (s *State) Linked(id string) []Linked {
	all := []Linked{}
	for _, unit := range s.Units {
		all = append(all, Linked{unit, false})
	}
	for _, tombstone := range s.Tombstones {
		if tombstone.Unit != nil {
			all = append(all, Linked{*tombstone.Unit, true})
		}
	}
	exists, member := map[string]bool{}, map[string]bool{}
	for _, unit := range all {
		exists[unit.Unit.ID] = true
	}
	member[id] = exists[id]
	for grown := exists[id]; grown; {
		grown = false
		for _, unit := range all {
			tied := slices.Clone(unit.Unit.Supersedes)
			if unit.SupersededBy != nil {
				tied = append(tied, *unit.SupersededBy)
			}
			tied = append(slices.DeleteFunc(tied, func(id string) bool { return !exists[id] }), unit.Unit.ID)
			if !slices.ContainsFunc(tied, func(id string) bool { return member[id] }) {
				continue
			}
			for _, id := range tied {
				grown = grown || !member[id]
				member[id] = true
			}
		}
	}
	return slices.DeleteFunc(all, func(unit Linked) bool { return !member[unit.Unit.ID] })
}

// Move brings memories to another scope, each with those it is tied to and with
// its history, so that a later erasure finds all of it in one place. The target is
// written first: after a failure in between, a memory is in both, and moving it
// once more completes the work.
func (s *Store) Move(ctx context.Context, from, to string, ids []string) error {
	if from == to {
		return nil
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	source, err := s.Scope(ctx, from)
	if err != nil {
		return err
	}
	target, err := s.Scope(ctx, to)
	if err != nil {
		return err
	}
	moving := map[string]bool{}
	for _, id := range ids {
		linked := source.Linked(id)
		if len(linked) == 0 && target.find(id) == nil && !target.retired(id) {
			return notFound(id)
		}
		for _, unit := range linked {
			moving[unit.Unit.ID] = true
		}
	}
	if len(moving) == 0 {
		return nil
	}

	// What an earlier try brought there is known by the time it was made.
	there := map[string]string{}
	for _, unit := range target.Units {
		there[unit.Unit.ID] = unit.CreatedAt
	}
	for _, tombstone := range target.Tombstones {
		there[tombstone.ID] = ""
		if tombstone.Unit != nil {
			there[tombstone.ID] = tombstone.Unit.CreatedAt
		}
	}
	arriving := map[string]bool{}
	arrives := func(unit StoredUnit) (bool, error) {
		created, known := there[unit.Unit.ID]
		if known && created != unit.CreatedAt {
			return false, domain.HTTPError(409, "memory_id_taken", fmt.Sprintf("移動先に、同じ ID の別の記憶 %s があります", unit.Unit.ID))
		}
		arriving[unit.Unit.ID] = !known
		return !known, nil
	}
	now := domain.Now()
	for _, unit := range source.Units {
		if !moving[unit.Unit.ID] {
			continue
		}
		if arrives, err := arrives(unit); err != nil {
			return err
		} else if arrives {
			unit.Unit.Scope = to
			target.Units = append(target.Units, unit)
		}
	}
	for _, tombstone := range source.Tombstones {
		if tombstone.Unit == nil || !moving[tombstone.ID] {
			continue
		}
		if arrives, err := arrives(*tombstone.Unit); err != nil {
			return err
		} else if arrives {
			unit := *tombstone.Unit
			unit.Unit.Scope = to
			tombstone.Unit = &unit
			target.Tombstones = append(target.Tombstones, tombstone)
		}
	}

	left := []AppliedPatch{}
	for _, patch := range source.History {
		stays, goes := patch, patch
		stays.Ops, goes.Ops = []any{}, []any{}
		for _, op := range patch.Ops {
			id := subject(op)
			if !moving[id] {
				stays.Ops = append(stays.Ops, op)
				continue
			}
			if arriving[id] {
				if record, _ := op.(domain.Object); record != nil {
					if unit, _ := record["unit"].(domain.Object); unit != nil {
						unit["scope"] = to
					}
				}
				goes.Ops = append(goes.Ops, op)
			}
		}
		if len(stays.Ops) > 0 {
			left = append(left, stays)
		}
		if len(goes.Ops) > 0 {
			target.History = append(target.History, goes)
		}
	}
	for id, arrives := range arriving {
		if !arrives {
			continue
		}
		patch, err := domain.NewUUIDv7()
		if err != nil {
			return err
		}
		target.History = append(target.History, AppliedPatch{PatchID: patch, AppliedAt: now, Ops: []any{map[string]any{"op": "move", "id": id, "from": from}}})
	}
	slices.SortStableFunc(target.History, func(a, b AppliedPatch) int { return timeOf(a.AppliedAt).Compare(timeOf(b.AppliedAt)) })
	if err := s.put(ctx, target, now); err != nil {
		return err
	}

	source.History = left
	source.Units = slices.DeleteFunc(source.Units, func(unit StoredUnit) bool { return moving[unit.Unit.ID] })
	source.Tombstones = slices.DeleteFunc(source.Tombstones, func(tombstone Tombstone) bool { return moving[tombstone.ID] })
	return s.put(ctx, source, now)
}

// subject is the memory that an entry of the history is about.
func subject(op any) string {
	record, _ := op.(domain.Object)
	if unit, ok := record["unit"].(domain.Object); ok {
		id, _ := unit["id"].(string)
		return id
	}
	id, _ := record["id"].(string)
	return id
}
