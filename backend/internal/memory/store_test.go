package memory

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
)

type fakeLog struct {
	events   map[string]domain.Event
	sessions map[string]string
}

func (l *fakeLog) Event(_ context.Context, id string) (*domain.Event, error) {
	event, ok := l.events[id]
	if !ok {
		return nil, nil
	}
	return &event, nil
}

func (l *fakeLog) Session(_ context.Context, id string) (*domain.Session, error) {
	project := l.sessions[id]
	return &domain.Session{SessionID: id, ProjectID: &project}, nil
}

func (l *fakeLog) say(id, session, text string, second int) domain.Evidence {
	ts := fmt.Sprintf("2026-01-01T00:00:%02dZ", second)
	l.events[id] = domain.Event{EventID: id, SessionID: session, Ts: ts, Kind: "user_message", Payload: domain.Object{"text": text}, Seq: int64(len(l.events) + 1)}
	return domain.Evidence{EventID: id, StatedAt: ts, Quote: text}
}

func newStore(t *testing.T) (*Store, *fakeLog) {
	t.Helper()
	blobs, err := blob.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := &fakeLog{events: map[string]domain.Event{}, sessions: map[string]string{}}
	return NewStore(blobs, log), log
}

func put(id, scope string, source domain.Evidence, supersedes ...string) domain.PatchOp {
	return domain.PatchOp{Op: "put", Unit: &domain.MemoryUnit{ID: id, Scope: scope, Content: source.Quote, Sources: []domain.Evidence{source}, Supersedes: append([]string{}, supersedes...)}}
}

func retire(id string) domain.PatchOp { return domain.PatchOp{Op: "retire", ID: id, Reason: "done"} }

func apply(store *Store, id string, ops ...domain.PatchOp) (PatchResult, error) {
	return store.Apply(context.Background(), domain.Patch{PatchID: id, RunID: "run", Ops: ops}, []string{domain.GlobalScope})
}

func mustApply(t *testing.T, store *Store, id string, ops ...domain.PatchOp) {
	t.Helper()
	if result, err := apply(store, id, ops...); err != nil || !result.Applied {
		t.Fatalf("%s: %+v, %v", id, result, err)
	}
}

func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("err = %v, want %q", err, text)
	}
}

func active(t *testing.T, store *Store, scope string) string {
	t.Helper()
	state, err := store.Scope(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, unit := range state.active() {
		ids = append(ids, unit.Unit.ID)
	}
	return strings.Join(ids, " ")
}

func TestEvidenceMustMatchTheEventWordForWord(t *testing.T) {
	store, log := newStore(t)
	source := log.say("e1", "s", "one two", 1)
	for name, change := range map[string]func(*domain.Evidence){
		"does not exist": func(e *domain.Evidence) { e.EventID = "missing" },
		"does not match": func(e *domain.Evidence) { e.StatedAt = "2026-01-01T00:00:09Z" },
		"not present":    func(e *domain.Evidence) { e.Quote = "one  two" },
	} {
		bad := source
		change(&bad)
		_, err := apply(store, "p", put("u", domain.GlobalScope, bad))
		wantError(t, err, name)
	}
	op := put("u", domain.GlobalScope, source)
	op.Unit.Sources = nil
	_, err := apply(store, "p", op)
	wantError(t, err, "at least one evidence")
}

func TestAMemoryCannotProveItself(t *testing.T) {
	store, log := newStore(t)
	source := log.say("e1", "s", "Use tabs", 1)
	note := log.events["e1"]
	note.Kind, note.Payload = "session_monitor_note", domain.Object{"content": "Use tabs"}
	log.events["e1"] = note
	_, err := apply(store, "p", put("u", domain.GlobalScope, source))
	wantError(t, err, "cannot prove itself")
}

func TestProjectMemoryNeedsEvidenceFromThatProject(t *testing.T) {
	store, log := newStore(t)
	log.sessions["joined"], log.sessions["other"] = "p1", "p2"
	// These sessions named no project yet when the words were said.
	mustApply(t, store, "p1", put("u1", "project:p1", log.say("e1", "joined", "early words", 1)))
	_, err := apply(store, "p2", put("u2", "project:p1", log.say("e2", "other", "foreign words", 2)))
	wantError(t, err, "does not belong to project p1")
}

func TestAReplayedPatchChangesNothing(t *testing.T) {
	store, log := newStore(t)
	source := log.say("e1", "s", "Use <tabs> & spaces", 1)
	mustApply(t, store, "p", put("u1", domain.GlobalScope, source))
	if result, err := apply(store, "p", put("u1", domain.GlobalScope, source)); err != nil || result.Applied {
		t.Fatalf("replay = %+v, %v", result, err)
	}
	_, err := apply(store, "p", put("u2", domain.GlobalScope, source))
	wantError(t, err, "different operations")
	state, _ := store.Scope(context.Background(), domain.GlobalScope)
	if state.Revision != 1 || state.History[0].RunID != "run" {
		t.Fatalf("state = %+v", state)
	}
}

func TestSupersededAndRetiredUnitsStayOutAndCannotReturn(t *testing.T) {
	store, log := newStore(t)
	source := log.say("e1", "s", "policy", 1)
	mustApply(t, store, "p1", put("old", domain.GlobalScope, source), put("gone", domain.GlobalScope, source))
	mustApply(t, store, "p2", put("new", domain.GlobalScope, source, "old"), retire("gone"))
	if got := active(t, store, domain.GlobalScope); got != "new" {
		t.Fatalf("active = %q", got)
	}
	if unit, err := store.Unit(context.Background(), []string{domain.GlobalScope}, "old"); unit != nil || err != nil {
		t.Fatalf("superseded unit = %v, %v", unit, err)
	}
	for text, op := range map[string]domain.PatchOp{
		"already exists":                     put("gone", domain.GlobalScope, source),
		"is retired":                         put("x", domain.GlobalScope, source, "gone"),
		"does not exist in":                  put("x", domain.GlobalScope, source, "missing"),
		"cannot supersede itself":            put("x", domain.GlobalScope, source, "x"),
		"does not exist in a readable scope": retire("gone"),
	} {
		_, err := apply(store, "p3", op)
		wantError(t, err, text)
	}
	_, err := apply(store, "p4", put("x", domain.GlobalScope, source), put("y", domain.GlobalScope, source, "x"))
	wantError(t, err, "same patch")
	_, err = apply(store, "p5", put("x", domain.GlobalScope, source), put("x", domain.GlobalScope, source))
	wantError(t, err, "more than once")
	log.sessions["s"] = "p"
	_, err = apply(store, "p6", put("x", domain.GlobalScope, source), put("y", "project:p", source))
	wantError(t, err, "single scope")
}

func TestConcurrentPatchesAreBothKept(t *testing.T) {
	store, log := newStore(t)
	source := log.say("e1", "s", "policy", 1)
	var group sync.WaitGroup
	for index := range 8 {
		group.Go(func() {
			if _, err := apply(store, fmt.Sprint("p", index), put(fmt.Sprint("u", index), domain.GlobalScope, source)); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if got := strings.Fields(active(t, store, domain.GlobalScope)); len(got) != 8 {
		t.Fatalf("active = %v", got)
	}
}

func TestSearchFindsJapaneseAndEnglishAndPrefersNewerOnATie(t *testing.T) {
	store, log := newStore(t)
	mustApply(t, store, "p",
		put("build", domain.GlobalScope, log.say("e1", "s", "Unity のビルド対象は Android です", 1)),
		put("test", domain.GlobalScope, log.say("e2", "s", "テストは pnpm check で実行する", 2)),
		put("older", domain.GlobalScope, log.say("e3", "s", "共通設定", 3)),
		put("newer", domain.GlobalScope, log.say("e4", "s", "共通設定", 4)),
	)
	for query, want := range map[string]string{
		"ビルド": "build", "android 対象": "build", "PNPM": "test", "共通設定": "newer older", "無関係": "",
	} {
		units, err := store.Search(context.Background(), []string{domain.GlobalScope}, query, 10)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, unit := range units {
			ids = append(ids, unit.ID)
		}
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
}

func TestACorruptStateIsAnErrorNotAnEmptyMemory(t *testing.T) {
	store, _ := newStore(t)
	if _, err := store.blobs.Put(context.Background(), stateKey(domain.GlobalScope), []byte(`{"version":99}`), "application/json"); err != nil {
		t.Fatal(err)
	}
	_, err := store.Scope(context.Background(), domain.GlobalScope)
	wantError(t, err, "not readable")
}
