package recorddb

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

func open(t *testing.T) *DB {
	t.Helper()
	db, err := Open(context.Background(), filepath.Join(t.TempDir(), "with space #1", "hub.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func add(t *testing.T, db *DB, id, session, project, text string) {
	t.Helper()
	event := domain.Event{EventID: id, SessionID: session, Ts: "2026-01-01T00:00:00Z", Actor: "user", Kind: "user_message",
		Payload: domain.Object{"text": text}, Meta: domain.EventMeta{NodeID: "n", HostOS: "linux"}}
	if project != "" {
		event.Meta.ProjectID = &project
	}
	if err := db.AppendEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
}

func ids(events []domain.Event, err error) string {
	if err != nil {
		return err.Error()
	}
	result := []string{}
	for _, event := range events {
		result = append(result, event.EventID)
	}
	return strings.Join(result, " ")
}

func TestStoredEventsCannotBeChanged(t *testing.T) {
	db := open(t)
	add(t, db, "e", "s", "", "hi")
	for _, statement := range []string{
		"UPDATE canonical_events SET actor = 'system'", "DELETE FROM canonical_events",
		"INSERT OR REPLACE INTO canonical_events SELECT NULL, event_id, session_id, NULL, ts, actor, kind, '{}', node_id, host_os, NULL, NULL FROM canonical_events",
	} {
		if _, err := db.sql.Exec(statement); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: %v", statement, err)
		}
	}
}

func TestAProjectOwnsAllThatWasSaidInTheSessionsItHasNow(t *testing.T) {
	db := open(t)
	ctx := context.Background()
	for session, project := range map[string]string{"s1": "p2", "s2": "p2", "s3": ""} {
		created := domain.Session{SessionID: session, NodeID: "n", CreatedAt: "2026-01-01T00:00:00Z"}
		if project != "" {
			created.ProjectID = &project
		}
		if _, err := db.EnsureSession(ctx, created); err != nil {
			t.Fatal(err)
		}
	}
	add(t, db, "early", "s1", "", "note")
	add(t, db, "joined", "s1", "p2", "note")
	add(t, db, "foreign", "s2", "p2", "note")
	add(t, db, "alone", "s3", "", "note")
	p1, p2, folder := "p1", "p2", "/p1"
	if err := db.MoveSession(ctx, "s1", &p1, &folder); err != nil {
		t.Fatal(err)
	}
	if moved, err := db.Session(ctx, "s1"); err != nil || *moved.ProjectID != p1 || *moved.Cwd != folder {
		t.Errorf("moved = %+v, %v", moved, err)
	}
	if got := ids(db.ReadEvents(ctx, EventQuery{ProjectID: &p2})); got != "foreign" {
		t.Errorf("left = %q", got)
	}
	if got := ids(db.ReadEvents(ctx, EventQuery{ProjectID: &p1})); got != "early joined" {
		t.Errorf("read = %q", got)
	}
	matches, err := db.SearchEvents(ctx, SearchQuery{Query: "note", ProjectID: &p1})
	if err != nil || len(matches) != 2 || matches[0].EventID != "joined" || matches[1].EventID != "early" {
		t.Errorf("search = %+v, %v", matches, err)
	}
}

func TestOnlyWhatWasWrittenIsFound(t *testing.T) {
	db := open(t)
	ctx := context.Background()
	put := func(id, kind string, payload domain.Object) {
		t.Helper()
		if err := db.AppendEvent(ctx, domain.Event{EventID: id, SessionID: "s", Ts: "2026-01-01T00:00:00Z", Actor: "agent", Kind: kind,
			Payload: payload, Meta: domain.EventMeta{NodeID: "n", HostOS: "linux"}}); err != nil {
			t.Fatal(err)
		}
	}
	put("said", "user_message", domain.Object{"text": "C:\\Work を開いて、\n\"Go\" で書いて。100% で"})
	put("call", "tool_call", domain.Object{"tool_call_id": "text-1", "name": "edit", "title": "a.go",
		"input": domain.Object{"path": "a.go", "edits": []any{domain.Object{"newText": "func Deep() {}"}}}})
	put("asked", "permission_requested", domain.Object{"text": "a.go", "title": "a.go"})
	put("measured", "turn_usage", domain.Object{"model": "direct:openai/a.go"})
	for query, want := range map[string]string{
		`c:\work`: "said", "、\n\"go\"": "said", `"Go"`: "said", "100%": "said", "1%": "",
		"func deep": "call", "a.go": "call", "newText": "", "text-1": "", "user_message": "",
	} {
		found := []string{}
		matches, err := db.SearchEvents(ctx, SearchQuery{Query: query})
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range matches {
			found = append(found, match.EventID)
		}
		if got := strings.Join(found, " "); got != want {
			t.Errorf("%q finds %q, want %q", query, got, want)
		}
	}
	for index := range 5 {
		put(fmt.Sprintf("more-%d", index), "thought", domain.Object{"text": strings.Repeat("長", 30) + "見つける" + strings.Repeat("い", 200)})
	}
	matches, err := db.SearchEvents(ctx, SearchQuery{Query: "見つける", Limit: 2})
	want := "…" + strings.Repeat("長", 20) + "見つける" + strings.Repeat("い", 100) + "…"
	if err != nil || len(matches) != 2 || matches[0].EventID != "more-4" || matches[0].Excerpt != want {
		t.Errorf("found %+v, %v", matches, err)
	}
}

func TestReadingBackwardsReturnsTheClosestEventsInOrder(t *testing.T) {
	db := open(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		add(t, db, id, "s", "", "x")
	}
	before := int64(4)
	if got := ids(db.ReadEvents(context.Background(), EventQuery{BeforeSeq: &before, Limit: 2})); got != "b c" {
		t.Fatalf("read = %q", got)
	}
}

// Going through all events of a kind takes longer with every session there is.
func TestWhatIsAskedOfASessionIsFoundByTheSession(t *testing.T) {
	db := open(t)
	for name, query := range map[string]string{
		"list": listSessions,
		"read": "SELECT event_id FROM canonical_events WHERE session_id = 's' AND " + sessionKind + " IN ('user_message') ORDER BY seq LIMIT 5",
	} {
		rows, err := db.sql.Query("EXPLAIN QUERY PLAN " + query)
		if err != nil {
			t.Fatal(err)
		}
		plan := ""
		for rows.Next() {
			var id, parent, unused int
			var step string
			if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
				t.Fatal(err)
			}
			plan += step + "\n"
		}
		_ = rows.Close()
		if !strings.Contains(plan, "canonical_events_session_seq") || strings.Contains(plan, "canonical_events_kind_seq") {
			t.Errorf("%s:\n%s", name, plan)
		}
	}
}

func TestReadingOneKindOfASession(t *testing.T) {
	db := open(t)
	add(t, db, "a", "s", "", "x")
	add(t, db, "b", "other", "", "x")
	session := "s"
	for kind, want := range map[string]string{"user_message": "a", "thought": ""} {
		if got := ids(db.ReadEvents(context.Background(), EventQuery{SessionID: &session, Kinds: []string{kind}})); got != want {
			t.Errorf("%s = %q", kind, got)
		}
	}
}

func TestACursorMovesOnlyForwardAndOnlyFromWhereItWas(t *testing.T) {
	db := open(t)
	ctx := context.Background()
	add(t, db, "a", "s", "", "x")
	add(t, db, "b", "s", "", "x")
	a, b := "a", "b"
	for _, test := range []struct {
		to       string
		expected *string
		want     string
	}{
		{"a", &b, "cursor_conflict"}, {"a", nil, ""}, {"b", nil, "cursor_conflict"}, {"b", &a, ""},
		{"a", &b, "cursor_regression"}, {"none", &b, "cursor_event_not_found"},
	} {
		_, err := db.SetCursor(ctx, "c", test.to, test.expected)
		got := ""
		if failure, ok := err.(*domain.Error); ok {
			got = failure.Code
		} else if err != nil {
			t.Fatal(err)
		}
		if got != test.want {
			t.Errorf("to %s = %q, want %q", test.to, got, test.want)
		}
	}
}

func TestAnOlderDatabaseIsRefusedInsteadOfBeingMisread(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.sqlite")
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec("PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := Open(context.Background(), path); err == nil || !strings.Contains(err.Error(), "schema version 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestActivityLeavesOutWhatWasSaid(t *testing.T) {
	db := open(t)
	for id, event := range map[string]domain.Event{
		"other": {SessionID: "s2", Kind: "turn_usage", Payload: domain.Object{"turn": 1}},
		"never": {SessionID: "s", Kind: "tool_result", Payload: domain.Object{"text": "refused"}},
		"tool":  {SessionID: "s", Kind: "tool_result", Payload: domain.Object{"text": "long", "started_at": "2026-01-01T00:00:00Z", "duration_ms": 5}},
	} {
		event.EventID, event.Ts, event.Actor = id, "2026-01-01T00:00:00Z", "agent"
		event.Meta = domain.EventMeta{NodeID: "n", HostOS: "linux"}
		if err := db.AppendEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	activity, err := db.SessionActivity(context.Background(), "s")
	if err != nil {
		t.Fatal(err)
	}
	if len(activity) != 1 || string(activity[0].Payload) != `{"started_at":"2026-01-01T00:00:00Z","duration_ms":5}` {
		t.Fatalf("activity = %+v", activity)
	}
}
