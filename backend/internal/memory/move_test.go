package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/blob"
	"github.com/minetake01/pod-harness/backend/internal/domain"
)

// failingBlobs refuses the writes after the first few.
type failingBlobs struct {
	blob.Store
	left int
}

func (b *failingBlobs) Put(ctx context.Context, key string, data []byte, contentType string) (blob.Metadata, error) {
	if b.left == 0 {
		return blob.Metadata{}, errors.New("disk full")
	}
	b.left--
	return b.Store.Put(ctx, key, data, contentType)
}

func TestMemoriesMoveWithAllThatBelongsToThem(t *testing.T) {
	const to = "project:p"
	// That many writes work at the first try; the second has to complete it.
	for _, works := range []int{2, 1, 0} {
		store, log := newStore(t)
		old := save(t, store, log.say("e1", "user_message", "Use tabs", 1))
		next := save(t, store, log.say("e2", "user_message", "Use spaces", 2), old)
		gone := save(t, store, log.say("e3", "user_message", "Use vi", 3))
		stays := save(t, store, log.say("e4", "user_message", "Be quick", 4))
		must(t, store.Edit(ctx, scope, next, "Use 2 spaces"))
		must(t, store.Delete(ctx, scope, gone))

		blobs := &failingBlobs{store.blobs, works}
		store.blobs = blobs
		if err := store.Move(ctx, scope, to, []string{next, gone}); (err == nil) != (works == 2) {
			t.Fatalf("%d writes work: %v", works, err)
		}
		blobs.left = 100
		must(t, store.Move(ctx, scope, to, []string{next, gone}))

		source, err := store.Scope(ctx, scope)
		must(t, err)
		target, err := store.Scope(ctx, to)
		must(t, err)
		if len(source.Units) != 1 || source.Units[0].Unit.ID != stays || len(source.Tombstones) != 0 {
			t.Errorf("%d: left = %+v", works, source)
		}
		if len(target.Units) != 2 || len(target.Tombstones) != 1 || target.Tombstones[0].ID != gone {
			t.Fatalf("%d: moved = %+v", works, target)
		}
		if unit := target.find(next); unit.Unit.Content != "Use 2 spaces" || unit.EditedAt == "" || *target.find(old).SupersededBy != next {
			t.Errorf("%d: moved = %+v", works, unit)
		}
		about := func(state *State) string {
			ids := []string{}
			for _, patch := range state.History {
				for _, op := range patch.Ops {
					ids = append(ids, subject(op))
				}
			}
			slices.Sort(ids)
			return strings.Join(ids, " ")
		}
		want := []string{old, old, next, next, next, gone, gone, gone}
		slices.Sort(want)
		if about(source) != stays || about(target) != strings.Join(want, " ") {
			t.Errorf("%d: history left %q, moved %q, want %q", works, about(source), about(target), want)
		}
		must(t, store.Restore(ctx, to, gone))
		must(t, store.Erase(ctx, to, next))
		if data, _ := store.blobs.Get(ctx, stateKey(to)); strings.Contains(string(data.Data), "2 spaces") {
			t.Errorf("%d: an erased memory left a trace: %s", works, data.Data)
		}
		wantError(t, store.Move(ctx, scope, to, []string{"mem-none"}), "mem-none")
	}
}

func TestMovingNeverOverwritesAnotherMemoryOfThatID(t *testing.T) {
	store, log := newStore(t)
	id := save(t, store, log.say("e1", "user_message", "Use tabs", 1))
	state := &State{Version: stateVersion, Scope: "project:p", Tombstones: []Tombstone{}, History: []AppliedPatch{}, Units: []StoredUnit{{
		Unit:     domain.MemoryUnit{ID: id, Scope: "project:p", Content: "Another", Sources: []domain.Evidence{}, Supersedes: []string{}},
		UnitTime: "2025-01-01T00:00:00Z", CreatedAt: "2025-01-01T00:00:00Z",
	}}}
	must(t, store.put(ctx, state, domain.Now()))
	wantError(t, store.Move(ctx, scope, "project:p", []string{id}), id)
	if got := active(t, store); got != "Use tabs" {
		t.Errorf("left = %q", got)
	}
}
