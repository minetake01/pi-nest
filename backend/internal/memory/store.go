package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
)

type EventLog interface {
	Event(ctx context.Context, id string) (*domain.Event, error)
	Session(ctx context.Context, id string) (*domain.Session, error)
}

type Store struct {
	blobs  blob.Store
	events EventLog
	// writing serializes patches: each one rewrites a whole scope.
	writing sync.Mutex
}

func NewStore(blobs blob.Store, events EventLog) *Store {
	return &Store{blobs: blobs, events: events}
}

// Scope reads one scope; a scope nobody wrote yet is empty and has no
// UpdatedAt.
func (s *Store) Scope(ctx context.Context, scope string) (*State, error) {
	object, err := s.blobs.Get(ctx, stateKey(scope))
	var failure *domain.Error
	if errors.As(err, &failure) && failure.Code == "blob_not_found" {
		return &State{Version: stateVersion, Scope: scope, Units: []StoredUnit{}, Tombstones: []Tombstone{}, History: []AppliedPatch{}}, nil
	}
	if err != nil {
		return nil, err
	}
	state, err := parseState(object.Data, scope)
	if err != nil {
		return nil, domain.HTTPError(500, "memory_state_corrupt", fmt.Sprintf("Memory state for %s is not readable: %v", scope, err))
	}
	return state, nil
}

func (s *Store) Search(ctx context.Context, scopes []string, query string, limit int) ([]domain.MemoryUnit, error) {
	active := []StoredUnit{}
	for _, scope := range scopes {
		state, err := s.Scope(ctx, scope)
		if err != nil {
			return nil, err
		}
		active = append(active, state.active()...)
	}
	ranked := rank(active, query)
	units := []domain.MemoryUnit{}
	for _, match := range ranked[:min(limit, len(ranked))] {
		units = append(units, match.Unit)
	}
	return units, nil
}

// Unit returns nil for a unit that does not exist or is no longer active.
func (s *Store) Unit(ctx context.Context, scopes []string, id string) (*domain.MemoryUnit, error) {
	for _, scope := range scopes {
		state, err := s.Scope(ctx, scope)
		if err != nil {
			return nil, err
		}
		if stored := state.find(id); stored != nil {
			if stored.SupersededBy != nil {
				return nil, nil
			}
			return &stored.Unit, nil
		}
	}
	return nil, nil
}

type PatchResult struct {
	PatchID string `json:"patch_id"`
	// Applied is false when the same patch had already been applied.
	Applied bool `json:"applied"`
}

// Apply checks a patch completely before the first change. All of its
// operations must land in one scope, because a scope is what is written at
// once. A retire names no scope, so scopes lists where to look besides those
// the patch itself mentions.
func (s *Store) Apply(ctx context.Context, patch domain.Patch, scopes []string) (PatchResult, error) {
	if len(patch.Ops) == 0 {
		return PatchResult{PatchID: patch.PatchID, Applied: true}, nil
	}
	s.writing.Lock()
	defer s.writing.Unlock()

	scopes = slices.Clone(scopes)
	for _, op := range patch.Ops {
		if op.Unit != nil && !slices.Contains(scopes, op.Unit.Scope) {
			scopes = append(scopes, op.Unit.Scope)
		}
	}
	states := make([]*State, 0, len(scopes))
	for _, scope := range scopes {
		state, err := s.Scope(ctx, scope)
		if err != nil {
			return PatchResult{}, err
		}
		states = append(states, state)
	}
	encoded, ops, err := encodeOps(patch.Ops)
	if err != nil {
		return PatchResult{}, err
	}
	// A replay comes first: its units already exist and would fail as duplicates.
	for _, state := range states {
		for _, previous := range state.History {
			if previous.PatchID != patch.PatchID {
				continue
			}
			before, err := domain.Marshal(previous.Ops)
			if err != nil {
				return PatchResult{}, err
			}
			if !bytes.Equal(before, encoded) {
				return PatchResult{}, domain.Invalid("patch."+patch.PatchID, "was already applied with different operations; use a new patch_id")
			}
			return PatchResult{PatchID: patch.PatchID}, nil
		}
	}

	seqs := map[string]int64{}
	batch := map[string]bool{}
	for _, op := range patch.Ops {
		id := op.ID
		if op.Unit != nil {
			id = op.Unit.ID
			if len(op.Unit.Sources) == 0 {
				return PatchResult{}, domain.Invalid("unit "+id+".sources", "must contain at least one evidence event")
			}
			for _, source := range op.Unit.Sources {
				seq, err := s.verify(ctx, op.Unit.Scope, source)
				if err != nil {
					return PatchResult{}, err
				}
				seqs[source.EventID] = seq
			}
		}
		if batch[id] {
			return PatchResult{}, domain.Invalid("ops."+id, "the same unit id appears more than once in this patch")
		}
		batch[id] = true
	}

	var target *State
	for _, op := range patch.Ops {
		var owner *State
		if op.Unit != nil {
			owner, err = checkPut(*op.Unit, states, batch)
		} else {
			owner, err = checkRetire(op.ID, states)
		}
		if err != nil {
			return PatchResult{}, err
		}
		if target != nil && target != owner {
			return PatchResult{}, domain.Invalid("patch", "all operations must target a single scope; send a separate patch for each scope")
		}
		target = owner
	}
	if err := checkAcyclic(target, patch.Ops); err != nil {
		return PatchResult{}, err
	}

	now := domain.Now()
	for _, op := range patch.Ops {
		if op.Unit == nil {
			target.Units = slices.DeleteFunc(target.Units, func(unit StoredUnit) bool { return unit.Unit.ID == op.ID })
			target.Tombstones = append(target.Tombstones, Tombstone{ID: op.ID, Reason: op.Reason, RetiredAt: now})
			continue
		}
		unitTime, seq := latest(op.Unit.Sources, seqs)
		target.Units = append(target.Units, StoredUnit{Unit: *op.Unit, UnitTime: unitTime, Seq: seq, CreatedAt: now})
		for _, id := range op.Unit.Supersedes {
			superseded := target.find(id)
			if superseded == nil {
				return PatchResult{}, domain.Invalid("unit "+op.Unit.ID+".supersedes", fmt.Sprintf("unit %s does not exist in %s", id, target.Scope))
			}
			if superseded.SupersededBy == nil {
				superseded.SupersededBy = &op.Unit.ID
			}
		}
	}
	target.Revision++
	target.UpdatedAt = now
	target.History = append(target.History, AppliedPatch{PatchID: patch.PatchID, AppliedAt: now, RunID: patch.RunID, Ops: ops})
	data, err := domain.Marshal(target)
	if err != nil {
		return PatchResult{}, err
	}
	if _, err := s.blobs.Put(ctx, stateKey(target.Scope), data, "application/json"); err != nil {
		return PatchResult{}, err
	}
	return PatchResult{PatchID: patch.PatchID, Applied: true}, nil
}

// encodeOps goes through decoded JSON so that keys are sorted the same way as
// in the operations read back from history.
func encodeOps(ops []domain.PatchOp) ([]byte, []any, error) {
	data, err := domain.Marshal(ops)
	if err != nil {
		return nil, nil, err
	}
	value, err := domain.Decode(data)
	if err != nil {
		return nil, nil, err
	}
	data, err = domain.Marshal(value)
	return data, value.([]any), err
}

func evidenceError(eventID, message string) error {
	return domain.Invalid("evidence "+eventID, message)
}

func (s *Store) verify(ctx context.Context, scope string, source domain.Evidence) (int64, error) {
	event, err := s.events.Event(ctx, source.EventID)
	if err != nil {
		return 0, err
	}
	if event == nil {
		return 0, evidenceError(source.EventID, "the event does not exist")
	}
	if event.Ts != source.StatedAt {
		return 0, evidenceError(source.EventID, fmt.Sprintf("stated_at %s does not match %s", source.StatedAt, event.Ts))
	}
	if event.Kind == "session_monitor_note" {
		return 0, evidenceError(source.EventID, "the event only repeats a memory, which cannot prove itself")
	}
	if !strings.Contains(event.Text(), source.Quote) {
		return 0, evidenceError(source.EventID, "the quote is not present in the event; copy it word for word from the event's text")
	}
	project := domain.ProjectOfScope(scope)
	if project == "" || (event.Meta.ProjectID != nil && *event.Meta.ProjectID == project) {
		return event.Seq, nil
	}
	// A session can join a project after it began; its earlier events name none.
	session, err := s.events.Session(ctx, event.SessionID)
	if err != nil {
		return 0, err
	}
	if session == nil || session.ProjectID == nil || *session.ProjectID != project {
		return 0, evidenceError(source.EventID, "the event does not belong to project "+project+"; cite an event of that project or use another scope")
	}
	return event.Seq, nil
}

func checkPut(unit domain.MemoryUnit, states []*State, batch map[string]bool) (*State, error) {
	var owner *State
	for _, state := range states {
		if state.find(unit.ID) != nil || state.retired(unit.ID) {
			return nil, domain.Invalid("unit."+unit.ID, "the unit id already exists or was retired in "+state.Scope+"; choose a new id, and to replace an existing unit name it in supersedes")
		}
		if state.Scope == unit.Scope {
			owner = state
		}
	}
	path := "unit." + unit.ID + ".supersedes"
	seen := map[string]bool{}
	for _, id := range unit.Supersedes {
		switch {
		case id == unit.ID:
			return nil, domain.Invalid(path, "a unit cannot supersede itself")
		case seen[id]:
			return nil, domain.Invalid(path, "duplicate target "+id)
		case batch[id]:
			return nil, domain.Invalid(path, fmt.Sprintf("target %s is changed by the same patch", id))
		case owner.retired(id):
			return nil, domain.Invalid(path, fmt.Sprintf("target %s is retired", id))
		case owner.find(id) == nil:
			return nil, domain.Invalid(path, fmt.Sprintf("target %s does not exist in %s", id, unit.Scope))
		}
		seen[id] = true
	}
	return owner, nil
}

func checkRetire(id string, states []*State) (*State, error) {
	var owner *State
	for _, state := range states {
		if state.find(id) == nil {
			continue
		}
		if owner != nil {
			return nil, domain.Invalid("retire."+id, "the unit id exists in more than one scope")
		}
		owner = state
	}
	if owner == nil {
		return nil, domain.Invalid("retire."+id, "the unit does not exist in a readable scope")
	}
	return owner, nil
}

func checkAcyclic(state *State, ops []domain.PatchOp) error {
	edges := map[string][]string{}
	for _, stored := range state.Units {
		edges[stored.Unit.ID] = stored.Unit.Supersedes
	}
	for _, op := range ops {
		if op.Unit != nil {
			edges[op.Unit.ID] = op.Unit.Supersedes
		}
	}
	visiting, visited := map[string]bool{}, map[string]bool{}
	var visit func(id string) error
	visit = func(id string) error {
		if visited[id] {
			return nil
		}
		if visiting[id] {
			return domain.Invalid("supersedes", "cycle detected at unit "+id)
		}
		visiting[id] = true
		for _, target := range edges[id] {
			if err := visit(target); err != nil {
				return err
			}
		}
		visited[id] = true
		return nil
	}
	for id := range edges {
		if err := visit(id); err != nil {
			return err
		}
	}
	return nil
}

func latest(sources []domain.Evidence, seqs map[string]int64) (string, int64) {
	best := sources[0]
	for _, source := range sources[1:] {
		order := timeOf(source.StatedAt).Compare(timeOf(best.StatedAt))
		if order > 0 || (order == 0 && seqs[source.EventID] > seqs[best.EventID]) {
			best = source
		}
	}
	return best.StatedAt, seqs[best.EventID]
}
