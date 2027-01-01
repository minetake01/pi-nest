package memory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/blob"
	"github.com/minetake01/pod-harness/backend/internal/domain"
)

type EventLog interface {
	Event(ctx context.Context, id string) (*domain.Event, error)
}

type Store struct {
	blobs  blob.Store
	events EventLog
	// writing serializes changes: each one rewrites a whole scope.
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

// Search returns up to limit memories that match query, best first. keep, when
// it is not nil, decides which memories may be returned; the ones it leaves
// out do not count towards limit.
func (s *Store) Search(ctx context.Context, scopes []string, query string, limit int, keep func(StoredUnit) (bool, error)) ([]StoredUnit, error) {
	active := []StoredUnit{}
	for _, scope := range scopes {
		state, err := s.Scope(ctx, scope)
		if err != nil {
			return nil, err
		}
		active = append(active, state.active()...)
	}
	result := []StoredUnit{}
	for _, unit := range rank(active, query) {
		if keep != nil {
			allowed, err := keep(unit)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		result = append(result, unit)
		if len(result) == limit {
			break
		}
	}
	return result, nil
}

// Unit returns nil for a unit that does not exist or is no longer active.
func (s *Store) Unit(ctx context.Context, scopes []string, id string) (*StoredUnit, error) {
	for _, scope := range scopes {
		state, err := s.Scope(ctx, scope)
		if err != nil {
			return nil, err
		}
		if stored := state.find(id); stored != nil {
			if stored.SupersededBy != nil {
				return nil, nil
			}
			return stored, nil
		}
	}
	return nil, nil
}

// Draft is a memory whose evidence was checked and that is not saved yet.
type Draft struct {
	unit StoredUnit
}

// Sources are the messages the draft was written from.
func (d Draft) Sources() []domain.Evidence { return d.unit.Unit.Sources }

// Draft checks the evidence against the event log. The time of a source is
// taken from the event, so its StatedAt need not be given.
func (s *Store) Draft(ctx context.Context, scope, content string, sources []domain.Evidence) (Draft, error) {
	if strings.TrimSpace(content) == "" {
		return Draft{}, domain.Invalid("content", "must not be blank")
	}
	stored := StoredUnit{Unit: domain.MemoryUnit{Scope: scope, Content: strings.TrimSpace(content), Supersedes: []string{}}}
	for _, source := range sources {
		event, err := s.evidence(ctx, source)
		if err != nil {
			return Draft{}, err
		}
		source.StatedAt = event.Ts
		stored.Unit.Sources = append(stored.Unit.Sources, source)
		// Only the user's words date a memory; an answer only explains them.
		if event.Kind == "user_message" && (stored.UnitTime == "" || !timeOf(event.Ts).Before(timeOf(stored.UnitTime))) {
			stored.UnitTime, stored.Seq = event.Ts, event.Seq
		}
	}
	if stored.UnitTime == "" {
		return Draft{}, domain.Invalid("sources", "must include a user_message: only what the user said is remembered")
	}
	return Draft{stored}, nil
}

func (s *Store) evidence(ctx context.Context, source domain.Evidence) (*domain.Event, error) {
	path := "source " + source.EventID
	event, err := s.events.Event(ctx, source.EventID)
	switch {
	case err != nil:
		return nil, err
	case event == nil:
		return nil, domain.Invalid(path, "the event does not exist")
	case event.Kind != "user_message" && event.Kind != "assistant_message":
		return nil, domain.Invalid(path, "is a "+event.Kind+"; cite a user_message, and an assistant_message only for what the user's words refer to")
	case strings.TrimSpace(source.Quote) == "":
		return nil, domain.Invalid(path, "the quote must not be blank")
	case !strings.Contains(event.Text(), source.Quote):
		return nil, domain.Invalid(path, "the quote is not present in the event; copy it word for word from the event's text")
	}
	return event, nil
}

// Related finds what the draft may repeat or change: the active memories of
// its scope that are closest to it, and the closest ones the user deleted.
func (s *Store) Related(ctx context.Context, draft Draft, limit int) (active []StoredUnit, deleted []Tombstone, err error) {
	state, err := s.Scope(ctx, draft.unit.Unit.Scope)
	if err != nil {
		return nil, nil, err
	}
	active = rank(state.active(), draft.unit.Unit.Content)
	gone, removed := []StoredUnit{}, map[string]Tombstone{}
	for _, tombstone := range state.Tombstones {
		if tombstone.Unit != nil {
			gone = append(gone, *tombstone.Unit)
			removed[tombstone.ID] = tombstone
		}
	}
	for _, unit := range rank(gone, draft.unit.Unit.Content) {
		deleted = append(deleted, removed[unit.Unit.ID])
	}
	return active[:min(limit, len(active))], deleted[:min(limit, len(deleted))], nil
}

// Save adds the draft and takes the memories it replaces out of use. One that
// says the same already is kept instead, and its id is returned.
func (s *Store) Save(ctx context.Context, draft Draft, replaces []string, runID string) (string, error) {
	stored := draft.unit
	err := s.change(ctx, stored.Unit.Scope, runID, func(state *State) (map[string]any, error) {
		for _, unit := range state.active() {
			if unit.Unit.Content == stored.Unit.Content {
				stored.Unit.ID = unit.Unit.ID
				return nil, nil
			}
		}
		stored.Unit.ID = state.newID()
		stored.Unit.Supersedes = append(stored.Unit.Supersedes, slices.Compact(slices.Sorted(slices.Values(replaces)))...)
		stored.CreatedAt = domain.Now()
		for _, id := range stored.Unit.Supersedes {
			old, err := state.current(id)
			if err != nil {
				return nil, err
			}
			if timeOf(old.Stated()).After(timeOf(stored.UnitTime)) {
				return nil, domain.Invalid("replaces "+id, "the user stated or edited this memory later than the words the draft cites, so it stays; drop the draft if the two disagree")
			}
			old.SupersededBy = &stored.Unit.ID
		}
		state.Units = append(state.Units, stored)
		return map[string]any{"op": "put", "unit": stored.Unit}, nil
	})
	return stored.Unit.ID, err
}

// Edit replaces the text of a memory by what the user wrote.
func (s *Store) Edit(ctx context.Context, scope, id, content string) error {
	return s.change(ctx, scope, "", func(state *State) (map[string]any, error) {
		unit, err := state.current(id)
		if err != nil {
			return nil, err
		}
		previous := unit.Unit.Content
		if previous == content {
			return nil, nil
		}
		unit.Unit.Content, unit.EditedAt = content, domain.Now()
		return map[string]any{"op": "edit", "id": id, "content": content, "previous": previous}, nil
	})
}

const deletedByUser = "Deleted by the user"

// Delete takes a memory out of use. Restore brings it back.
func (s *Store) Delete(ctx context.Context, scope, id string) error {
	return s.change(ctx, scope, "", func(state *State) (map[string]any, error) {
		unit, err := state.current(id)
		if err != nil {
			return nil, err
		}
		kept := *unit
		state.Units = slices.DeleteFunc(state.Units, func(unit StoredUnit) bool { return unit.Unit.ID == id })
		state.Tombstones = append(state.Tombstones, Tombstone{ID: id, Reason: deletedByUser, RetiredAt: domain.Now(), Unit: &kept})
		return map[string]any{"op": "retire", "id": id, "reason": deletedByUser}, nil
	})
}

func (s *Store) Restore(ctx context.Context, scope, id string) error {
	return s.change(ctx, scope, "", func(state *State) (map[string]any, error) {
		index := slices.IndexFunc(state.Tombstones, func(tombstone Tombstone) bool { return tombstone.ID == id && tombstone.Unit != nil })
		if index < 0 {
			return nil, notFound(id)
		}
		state.Units = append(state.Units, *state.Tombstones[index].Unit)
		state.Tombstones = slices.Delete(state.Tombstones, index, index+1)
		return map[string]any{"op": "restore", "id": id}, nil
	})
}

// Traces names what identifies a memory in other records: its id and the
// messages it was written from.
func (s *Store) Traces(ctx context.Context, scope, id string) ([]string, error) {
	state, err := s.Scope(ctx, scope)
	if err != nil {
		return nil, err
	}
	if state.find(id) == nil && !state.retired(id) {
		return nil, notFound(id)
	}
	traces := []string{id}
	for _, patch := range state.History {
		for _, op := range patch.Ops {
			record, _ := op.(domain.Object)
			unit, _ := record["unit"].(domain.Object)
			if unit["id"] != id {
				continue
			}
			sources, _ := unit["sources"].([]any)
			for _, source := range sources {
				record, _ := source.(domain.Object)
				if event, ok := record["event_id"].(string); ok {
					traces = append(traces, event)
				}
			}
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(traces))), nil
}

// Erase removes a memory, in use or not, together with its history.
func (s *Store) Erase(ctx context.Context, scope, id string) error {
	return s.change(ctx, scope, "", func(state *State) (map[string]any, error) {
		if state.find(id) == nil && !state.retired(id) {
			return nil, notFound(id)
		}
		state.Units = slices.DeleteFunc(state.Units, func(unit StoredUnit) bool { return unit.Unit.ID == id })
		state.Tombstones = slices.DeleteFunc(state.Tombstones, func(tombstone Tombstone) bool { return tombstone.ID == id })
		for index := range state.History {
			state.History[index].Ops = slices.DeleteFunc(state.History[index].Ops, func(op any) bool {
				record, _ := op.(domain.Object)
				unit, _ := record["unit"].(domain.Object)
				return record["id"] == id || unit["id"] == id
			})
		}
		state.History = slices.DeleteFunc(state.History, func(patch AppliedPatch) bool { return len(patch.Ops) == 0 })
		return map[string]any{}, nil
	})
}

// change rewrites one scope. edit returns what the history keeps: nil when
// nothing changed, and an empty operation for a change it must not mention.
func (s *Store) change(ctx context.Context, scope, runID string, edit func(*State) (map[string]any, error)) error {
	s.writing.Lock()
	defer s.writing.Unlock()
	state, err := s.Scope(ctx, scope)
	if err != nil {
		return err
	}
	op, err := edit(state)
	if err != nil || op == nil {
		return err
	}
	now := domain.Now()
	if len(op) > 0 {
		id, err := domain.NewUUIDv7()
		if err != nil {
			return err
		}
		state.History = append(state.History, AppliedPatch{PatchID: id, AppliedAt: now, RunID: runID, Ops: []any{op}})
	}
	return s.put(ctx, state, now)
}

func (s *Store) put(ctx context.Context, state *State, now string) error {
	state.Revision++
	state.UpdatedAt = now
	data, err := domain.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.blobs.Put(ctx, stateKey(state.Scope), data, "application/json")
	return err
}

func notFound(id string) error {
	return domain.HTTPError(404, "memory_not_found", fmt.Sprintf("記憶 %s はありません", id))
}

// newID is short, because models copy it.
func (s *State) newID() string {
	for {
		var value [4]byte
		_, _ = rand.Read(value[:])
		if id := "mem-" + hex.EncodeToString(value[:]); s.find(id) == nil && !s.retired(id) {
			return id
		}
	}
}

// current is a memory in use, to be changed in place.
func (s *State) current(id string) (*StoredUnit, error) {
	unit := s.find(id)
	if unit == nil || unit.SupersededBy != nil {
		return nil, notFound(id)
	}
	return unit, nil
}
