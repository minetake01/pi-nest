package memory

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/blob"
	"github.com/minetake01/pod-harness/backend/internal/domain"
)

type fakeLog map[string]domain.Event

func (l fakeLog) Event(_ context.Context, id string) (*domain.Event, error) {
	event, ok := l[id]
	if !ok {
		return nil, nil
	}
	return &event, nil
}

func (l fakeLog) say(id, kind, text string, second int) domain.Evidence {
	l[id] = domain.Event{EventID: id, SessionID: "s", Ts: fmt.Sprintf("2026-01-01T00:00:%02dZ", second), Kind: kind, Payload: domain.Object{"text": text}, Seq: int64(len(l) + 1)}
	return domain.Evidence{EventID: id, Quote: text}
}

const scope = domain.GlobalScope

var ctx = context.Background()

func newStore(t *testing.T) (*Store, fakeLog) {
	t.Helper()
	blobs, err := blob.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := fakeLog{}
	return NewStore(blobs, log), log
}

func save(t *testing.T, store *Store, source domain.Evidence, replaces ...string) string {
	t.Helper()
	draft, err := store.Draft(ctx, scope, source.Quote, []domain.Evidence{source})
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Save(ctx, draft, replaces, "run")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("err = %v, want %q", err, text)
	}
}

func active(t *testing.T, store *Store) string {
	t.Helper()
	state, err := store.Scope(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	contents := []string{}
	for _, unit := range state.active() {
		contents = append(contents, unit.Unit.Content)
	}
	return strings.Join(contents, "|")
}

func TestAMemoryIsWrittenFromTheUsersOwnWords(t *testing.T) {
	store, log := newStore(t)
	asked := log.say("e1", "assistant_message", "1: tabs, 2: spaces", 1)
	said := log.say("e2", "user_message", "Option 1", 2)
	note := log.say("e3", "session_monitor_note", "Use tabs", 3)
	for want, sources := range map[string][]domain.Evidence{
		"does not exist":              {{EventID: "missing", Quote: "x"}},
		"not present":                 {{EventID: "e2", Quote: "option  1"}},
		"must not be blank":           {{EventID: "e2", Quote: " "}},
		"is a session_monitor_note":   {said, note},
		"must include a user_message": {asked},
	} {
		_, err := store.Draft(ctx, scope, "Tabs", sources)
		wantError(t, err, want)
	}
	draft, err := store.Draft(ctx, scope, "Tabs", []domain.Evidence{said, asked})
	must(t, err)
	if draft.unit.UnitTime != "2026-01-01T00:00:02Z" || draft.Sources()[1].StatedAt != "2026-01-01T00:00:01Z" {
		t.Fatalf("draft = %+v", draft)
	}
}

func TestAReplacedMemoryIsOutOfUse(t *testing.T) {
	store, log := newStore(t)
	old := save(t, store, log.say("e1", "user_message", "Use tabs", 1))
	next := log.say("e2", "user_message", "Use spaces", 2)
	id := save(t, store, next, old)
	if got := active(t, store); got != "Use spaces" {
		t.Fatalf("active = %q", got)
	}
	if again := save(t, store, next); again != id {
		t.Fatalf("the same memory was saved twice: %s, %s", id, again)
	}
	draft, err := store.Draft(ctx, scope, "Other", []domain.Evidence{next})
	must(t, err)
	_, err = store.Save(ctx, draft, []string{old}, "run")
	wantError(t, err, "はありません")
}

func TestWhatTheUserEditedYieldsOnlyToLaterWords(t *testing.T) {
	store, log := newStore(t)
	id := save(t, store, log.say("e1", "user_message", "Use tabs", 1))
	must(t, store.Edit(ctx, scope, id, "Use tabs in Go"))
	unit, err := store.Unit(ctx, []string{scope}, id)
	if err != nil || unit.Unit.Content != "Use tabs in Go" || unit.EditedAt == "" || unit.Stated() != unit.EditedAt {
		t.Fatalf("unit = %+v, %v", unit, err)
	}
	draft, err := store.Draft(ctx, scope, "Use spaces", []domain.Evidence{log.say("e2", "user_message", "Use spaces", 2)})
	must(t, err)
	_, err = store.Save(ctx, draft, []string{id}, "run")
	wantError(t, err, "stated or edited this memory later")
	later := log.say("e3", "user_message", "Spaces after all", 3)
	event := log["e3"]
	event.Ts = "2999-01-01T00:00:00Z"
	log["e3"] = event
	save(t, store, later, id)
	if got := active(t, store); got != "Spaces after all" {
		t.Fatalf("active = %q", got)
	}
}

func TestADeletedMemoryIsShownToTheRunnerAndCanReturn(t *testing.T) {
	store, log := newStore(t)
	source := log.say("e1", "user_message", "Use tabs", 1)
	id := save(t, store, source)
	must(t, store.Delete(ctx, scope, id))
	if got := active(t, store); got != "" {
		t.Fatalf("active = %q", got)
	}
	draft, err := store.Draft(ctx, scope, "Use tabs always", []domain.Evidence{source})
	must(t, err)
	existing, deleted, err := store.Related(ctx, draft, 5)
	if err != nil || len(existing) != 0 || len(deleted) != 1 || deleted[0].Unit.Unit.Content != "Use tabs" {
		t.Fatalf("related = %+v, %+v, %v", existing, deleted, err)
	}
	must(t, store.Restore(ctx, scope, id))
	if got := active(t, store); got != "Use tabs" {
		t.Fatalf("active = %q", got)
	}
	wantError(t, store.Restore(ctx, scope, id), "はありません")
	wantError(t, store.Delete(ctx, scope, "mem-0"), "はありません")
}

func TestAnErasedMemoryLeavesNothingBehind(t *testing.T) {
	store, log := newStore(t)
	id := save(t, store, log.say("e1", "user_message", "the secret", 1))
	save(t, store, log.say("e2", "user_message", "the rest", 2))
	must(t, store.Edit(ctx, scope, id, "the edited secret"))
	must(t, store.Delete(ctx, scope, id))
	traces, err := store.Traces(ctx, scope, id)
	if err != nil || strings.Join(traces, " ") != "e1 "+id {
		t.Fatalf("traces = %v, %v", traces, err)
	}
	must(t, store.Erase(ctx, scope, id))
	object, err := store.blobs.Get(ctx, stateKey(scope))
	must(t, err)
	if stored := string(object.Data); strings.Contains(stored, "secret") || strings.Contains(stored, id) || !strings.Contains(stored, "the rest") {
		t.Fatalf("stored = %s", stored)
	}
	wantError(t, store.Erase(ctx, scope, id), "はありません")
}

func TestConcurrentChangesAreAllKept(t *testing.T) {
	store, log := newStore(t)
	drafts := []Draft{}
	for index := range 8 {
		source := log.say(fmt.Sprint("e", index), "user_message", fmt.Sprint("policy ", index), index)
		draft, err := store.Draft(ctx, scope, source.Quote, []domain.Evidence{source})
		must(t, err)
		drafts = append(drafts, draft)
	}
	var group sync.WaitGroup
	for _, draft := range drafts {
		group.Go(func() {
			if _, err := store.Save(ctx, draft, nil, "run"); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if got := strings.Split(active(t, store), "|"); len(got) != 8 {
		t.Fatalf("active = %v", got)
	}
}

func TestSearchFindsJapaneseAndEnglishAndPrefersNewerOnATie(t *testing.T) {
	store, log := newStore(t)
	save(t, store, log.say("e1", "user_message", "Unity のビルド対象は Android です", 1))
	save(t, store, log.say("e2", "user_message", "テストは pnpm check で実行する", 2))
	save(t, store, log.say("e3", "user_message", "共通設定は a", 3))
	edited := save(t, store, log.say("e4", "user_message", "共通設定は b", 4))
	for query, want := range map[string]string{
		"ビルド": "Unity のビルド対象は Android です", "android 対象": "Unity のビルド対象は Android です",
		"PNPM": "テストは pnpm check で実行する", "共通設定": "共通設定は b|共通設定は a", "無関係": "",
	} {
		if got := found(t, store, query); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	must(t, store.Edit(ctx, scope, edited, "別の内容"))
	if got := found(t, store, "共通設定"); got != "共通設定は a" {
		t.Errorf("a corrected memory was found by its old words: %q", got)
	}
}

func TestSearchTakesEnglishByTheWord(t *testing.T) {
	store, log := newStore(t)
	save(t, store, log.say("e1", "user_message", "Session Monitor はやり直しを admin に任せる", 1))
	save(t, store, log.say("e2", "user_message", "SessionStats.tsx の凡例", 2))
	save(t, store, log.say("e3", "user_message", "CLIProxyAPI は go で書く", 3))
	for query, want := range map[string]string{
		"in": "", "stats": "", "go": "CLIProxyAPI は go で書く", "CLIProxy": "CLIProxyAPI は go で書く", "tsx": "SessionStats.tsx の凡例",
	} {
		if got := found(t, store, query); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
}

func found(t *testing.T, store *Store, query string) string {
	t.Helper()
	units, err := store.Search(ctx, []string{scope}, query, 10, nil)
	must(t, err)
	contents := []string{}
	for _, unit := range units {
		contents = append(contents, unit.Unit.Content)
	}
	return strings.Join(contents, "|")
}

func TestSearchLeavesOutMemoriesWithoutCountingThemLimit(t *testing.T) {
	store, log := newStore(t)
	save(t, store, log.say("e1", "user_message", "Use tabs", 1))
	save(t, store, log.say("e2", "user_message", "Use tabs in Go", 2))
	units, err := store.Search(ctx, []string{scope}, "Use tabs", 1, func(unit StoredUnit) (bool, error) {
		return !strings.Contains(unit.Unit.Content, " in Go"), nil
	})
	must(t, err)
	if len(units) != 1 || units[0].Unit.Content != "Use tabs" {
		t.Fatalf("units = %+v", units)
	}
}

// A state written before memories could be edited has other ids, whole patches
// in its history, and tombstones without the memory.
func TestAnEarlierStateIsStillRead(t *testing.T) {
	store, _ := newStore(t)
	unit := `{"id":"old-slug","scope":"global","content":"Use tabs","sources":[{"event_id":"e1","stated_at":"2026-01-01T00:00:00Z","quote":"tabs"}],"supersedes":[]}`
	_, err := store.blobs.Put(ctx, stateKey(scope), []byte(`{"version":2,"scope":"global","revision":1,"updated_at":"2026-01-01T00:00:00Z",
		"units":[{"unit":`+unit+`,"unit_time":"2026-01-01T00:00:00Z","seq":1,"created_at":"2026-01-01T00:00:00Z","superseded_by":null}],
		"tombstones":[{"id":"gone","reason":"obsolete","retired_at":"2026-01-01T00:00:00Z"}],
		"history":[{"patch_id":"p","applied_at":"2026-01-01T00:00:00Z","run_id":"r","ops":[{"op":"put","unit":`+unit+`}]}]}`), "application/json")
	must(t, err)
	must(t, store.Edit(ctx, scope, "old-slug", "Use spaces"))
	wantError(t, store.Restore(ctx, scope, "gone"), "はありません")
	must(t, store.Erase(ctx, scope, "gone"))
	must(t, store.Erase(ctx, scope, "old-slug"))
	if state, err := store.Scope(ctx, scope); err != nil || len(state.Units)+len(state.Tombstones)+len(state.History) != 0 {
		t.Fatalf("state = %+v, %v", state, err)
	}
}

func TestACorruptStateIsAnErrorNotAnEmptyMemory(t *testing.T) {
	store, _ := newStore(t)
	if _, err := store.blobs.Put(ctx, stateKey(scope), []byte(`{"version":99}`), "application/json"); err != nil {
		t.Fatal(err)
	}
	_, err := store.Scope(ctx, scope)
	wantError(t, err, "not readable")
}
