package memoryrunner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/memory"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
)

type call struct {
	name string
	args map[string]any
}

type fixture struct {
	runner  *Runner
	db      *recorddb.DB
	store   *memory.Store
	prompts []string
	// answers are the tool calls of the coming model calls; after them the model
	// only says that it is done.
	answers [][]call
	fail    bool
	idle    bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{idle: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.prompts = append(f.prompts, string(body))
		if f.fail {
			http.Error(w, `{"error":{"message":"no credit"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		delta, finish := map[string]any{"role": "assistant", "content": "done"}, "stop"
		if len(f.answers) > 0 {
			calls := []any{}
			for index, call := range f.answers[0] {
				args, _ := json.Marshal(call.args)
				calls = append(calls, map[string]any{"index": index, "id": fmt.Sprintf("c%d-%d", len(f.prompts), index), "type": "function",
					"function": map[string]any{"name": call.name, "arguments": string(args)}})
			}
			f.answers = f.answers[1:]
			delta, finish = map[string]any{"role": "assistant", "tool_calls": calls}, "tool_calls"
		}
		chunk, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprint(w, "data: "+string(chunk)+"\n\n"+
			`data: {"id":"x","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	settings := fmt.Sprintf(`{"providers":{"openai-compatible":{"base_url":"%s/v1"}},"manual_models":[{"backend":"direct","provider":"openai-compatible","model":"fake","capabilities":{"tools":true}}]}`, server.URL)
	for name, content := range map[string]string{"models.json": settings, "models.dev.json": `{"x":{}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	models, err := modelhost.Open(context.Background(), modelhost.Config{Dir: dir, SettingsPath: filepath.Join(dir, "models.json")})
	if err != nil {
		t.Fatal(err)
	}
	if f.db, err = recorddb.Open(context.Background(), filepath.Join(dir, "hub.sqlite")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	blobs, err := blob.NewLocal(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	f.store = memory.NewStore(blobs, f.db)
	f.runner, err = New(Config{Dir: filepath.Join(dir, "runner"), DB: f.db, Memory: f.store, Models: models, Idle: func() bool { return f.idle }, Logger: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) say(t *testing.T, id, kind, text string) {
	t.Helper()
	if err := f.db.AppendEvent(context.Background(), domain.Event{EventID: id, SessionID: "s", Ts: "2026-01-01T00:00:00Z", Actor: "user", Kind: kind,
		Payload: domain.Object{"text": text}, Meta: domain.EventMeta{NodeID: "n", HostOS: "linux"}}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) run(t *testing.T) []domain.MemoryRun {
	t.Helper()
	if err := f.runner.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	runs, err := f.db.MemoryRuns(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestTheRunnerStartsOffAndRefusesAModelItCannotCall(t *testing.T) {
	f := newFixture(t)
	if status := f.runner.Status(); status.Enabled || !status.OnlyWhenIdle {
		t.Fatalf("status = %+v", status)
	}
	if err := f.runner.Configure(Settings{Enabled: true, Model: "direct:openai/unknown", IntervalMS: 1000}); err == nil {
		t.Fatal("an unusable model was accepted")
	}
	if err := f.runner.Configure(Settings{Enabled: true, Model: "direct:openai-compatible/fake", IntervalMS: 1000}); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(f.runner.config)
	if err != nil || !reopened.Status().Enabled {
		t.Fatalf("settings were not kept: %+v, %v", reopened, err)
	}
}

func (f *fixture) enable(t *testing.T) {
	t.Helper()
	if err := f.runner.Configure(Settings{Enabled: true, Model: "direct:openai-compatible/fake", IntervalMS: 1000, OnlyWhenIdle: true}); err != nil {
		t.Fatal(err)
	}
}

func draftOf(event, quote, content string) call {
	return call{"memory_draft", map[string]any{"content": content, "project_id": "global", "sources": []any{map[string]any{"event_id": event, "quote": quote}}}}
}

var review = call{"memory_review", map[string]any{}}

func saveOf(draft string, replaces ...string) call {
	return call{"memory_save", map[string]any{"draft_id": draft, "replaces": replaces}}
}

func (f *fixture) memories(t *testing.T) []memory.StoredUnit {
	t.Helper()
	units, err := f.store.Search(context.Background(), []string{domain.GlobalScope}, "rule", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	return units
}

func TestEachMessageIsDealtWithOnceAndAFailureIsRepeated(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.say(t, "e1", "user_message", "Remember the tabs rule")
	f.say(t, "e2", "assistant_message", "assistant words")

	f.idle = false
	if runs := f.run(t); len(runs) != 0 {
		t.Fatalf("ran while a session was busy: %+v", runs)
	}
	f.idle, f.fail = true, true
	if runs := f.run(t); len(runs) != 1 || runs[0].Status != "failed" || runs[0].Error == "" {
		t.Fatalf("runs = %+v", runs)
	}
	f.fail = false
	attempts := len(f.prompts)
	f.answers = [][]call{{draftOf("e1", "the tabs rule", "The tabs rule")}, {review}, {saveOf("d1")}}
	runs := f.run(t)
	if len(runs) != 2 || runs[0].Status != "completed" || runs[0].EventCount != 1 || runs[0].Turn.Tools["memory_save"] != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	prompt := f.prompts[attempts]
	if !strings.Contains(prompt, "Remember the tabs rule") || strings.Contains(prompt, "assistant words") || strings.Contains(prompt, `"memory_search"`) {
		t.Fatalf("prompt = %s", prompt)
	}
	if units := f.memories(t); len(units) != 1 || units[0].Unit.Content != "The tabs rule" {
		t.Fatalf("memories = %+v", units)
	}
	if runs := f.run(t); len(runs) != 2 {
		t.Fatalf("a processed message was reviewed again: %+v", runs)
	}
}

func TestWhatIsSaidInASessionKeptOutOfMemoryIsNotRead(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	ctx := context.Background()
	if _, err := f.db.EnsureSession(ctx, domain.Session{SessionID: "private", NodeID: "n", CreatedAt: domain.Now(), NoMemory: true}); err != nil {
		t.Fatal(err)
	}
	private := func(id string) {
		t.Helper()
		if err := f.db.AppendEvent(ctx, domain.Event{EventID: id, SessionID: "private", Ts: "2026-01-01T00:00:00Z", Actor: "user", Kind: "user_message",
			Payload: domain.Object{"text": "the secret rule"}, Meta: domain.EventMeta{NodeID: "n", HostOS: "linux"}}); err != nil {
			t.Fatal(err)
		}
	}
	private("p1")
	if runs := f.run(t); len(runs) != 0 || len(f.prompts) != 0 {
		t.Fatalf("runs = %+v, prompts = %q", runs, f.prompts)
	}
	f.say(t, "e1", "user_message", "the tabs rule")
	private("p2")
	f.answers = [][]call{{draftOf("e1", "the tabs rule", "The tabs rule")}, {review}, {saveOf("d1")}}
	runs := f.run(t)
	if len(runs) != 1 || runs[0].Status != "completed" || runs[0].EventCount != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	if runs := f.run(t); len(runs) != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	if all := strings.Join(f.prompts, ""); !strings.Contains(all, "the tabs rule") || strings.Contains(all, "the secret rule") {
		t.Fatalf("prompts = %s", all)
	}
}

func TestARunThatLeavesAMessageUndoneFails(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.say(t, "e1", "user_message", "Remember the tabs rule")
	f.answers = [][]call{{draftOf("e1", "not said", "Something else")}}
	runs := f.run(t)
	if runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "e1") || f.runner.failures != 1 {
		t.Fatalf("runs = %+v, failures = %d", runs, f.runner.failures)
	}
	if last := f.prompts[len(f.prompts)-1]; !strings.Contains(last, "You are not done.") {
		t.Fatalf("the model was not reminded: %s", last)
	}
	// Reminded, it can still finish.
	f.answers = [][]call{{}, {{"message_skip", map[string]any{"event_id": "e1", "reason": "only an instruction"}}}}
	f.answers[0] = []call{review}
	runs = f.run(t)
	if runs[0].Status != "completed" || len(runs[0].LeftOut) != 1 || runs[0].LeftOut[0].Reason != "only an instruction" || f.runner.failures != 0 {
		t.Fatalf("runs = %+v", runs[0])
	}
}

func TestADraftIsComparedBeforeItIsSaved(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.say(t, "e1", "user_message", "the tabs rule")
	f.answers = [][]call{{draftOf("e1", "the tabs rule", "The tabs rule")}, {review}, {saveOf("d1")}}
	f.run(t)
	old := f.memories(t)[0].Unit.ID
	f.say(t, "e2", "user_message", "the tabs rule is now a spaces rule")
	f.answers = [][]call{{draftOf("e2", "a spaces rule", "The spaces rule")}, {saveOf("d1", old)}, {review}, {saveOf("d1", old)}}
	start := len(f.prompts)
	if runs := f.run(t); runs[0].Status != "completed" {
		t.Fatalf("runs = %+v", runs[0])
	}
	if !strings.Contains(f.prompts[start+2], "call memory_review first") || !strings.Contains(f.prompts[start+3], old) {
		t.Fatalf("prompts = %s", f.prompts[start+3])
	}
	if units := f.memories(t); len(units) != 1 || units[0].Unit.Content != "The spaces rule" {
		t.Fatalf("memories = %+v", units)
	}
}

func TestTheRunnerReadsOnlyWhatWasSaid(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	f.say(t, "e1", "assistant_message", "1: tabs, 2: spaces")
	f.say(t, "e2", "tool_result", "a memory somebody looked up")
	f.say(t, "e3", "user_message", "Option 1")
	unscoped := draftOf("e3", "Option 1", "Tabs rule")
	delete(unscoped.args, "project_id")
	f.answers = [][]call{{{"conversation_read", map[string]any{"event_id": "e3"}}}, {unscoped}, {draftOf("e3", "Option 1", "Tabs rule")}, {review}, {saveOf("d1")}}
	if runs := f.run(t); runs[0].Status != "completed" {
		t.Fatalf("runs = %+v", runs[0])
	}
	last := f.prompts[len(f.prompts)-1]
	if !strings.Contains(last, "1: tabs, 2: spaces") || strings.Contains(last, "somebody looked up") || !strings.Contains(last, "there is no project") {
		t.Fatalf("prompt = %s", last)
	}
}

func TestForgettingRemovesOnlyTheRunsThatMentionIt(t *testing.T) {
	f := newFixture(t)
	f.enable(t)
	stored := func(text string) bool {
		found := false
		ids, err := f.runner.sessions.IDs()
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			session, err := f.runner.sessions.Load(id)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(session.Messages)
			found = found || strings.Contains(string(data), text)
		}
		return found
	}
	for _, id := range []string{"e1", "e2"} {
		f.say(t, id, "user_message", "words of "+id)
		f.answers = [][]call{{{"message_skip", map[string]any{"event_id": id, "reason": "reason of " + id}}}}
		f.run(t)
	}
	before := countFiles(t, filepath.Join(f.runner.config.Dir, "snapshots"))
	f.runner.running = true
	if err := f.runner.Forget(context.Background(), []string{"e1"}); err == nil {
		t.Fatal("forgot while a run was writing")
	}
	f.runner.running = false
	if err := f.runner.Forget(context.Background(), []string{"e1"}); err != nil {
		t.Fatal(err)
	}
	if stored("words of e1") || !stored("words of e2") {
		t.Fatal("the wrong transcripts were removed")
	}
	if after := countFiles(t, filepath.Join(f.runner.config.Dir, "snapshots")); after == 0 || after >= before {
		t.Fatalf("snapshots: %d before, %d after", before, after)
	}
	runs, err := f.db.MemoryRuns(context.Background(), 10)
	if err != nil || len(runs) != 2 || len(runs[1].LeftOut) != 0 || len(runs[0].LeftOut) != 1 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}
