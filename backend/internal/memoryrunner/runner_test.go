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

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
)

type noTools struct{}

func (noTools) HarnessTool(context.Context, string, map[string]any, *string) (json.RawMessage, error) {
	return nil, fmt.Errorf("unexpected tool call")
}

func (noTools) RunnerTool(context.Context, string, string, map[string]any) (json.RawMessage, error) {
	return nil, fmt.Errorf("unexpected tool call")
}

type fixture struct {
	runner  *Runner
	db      *hubdb.DB
	prompts []string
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
		fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`+"\n\n"+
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
	if f.db, err = hubdb.Open(context.Background(), filepath.Join(dir, "hub.sqlite")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	f.runner, err = New(Config{Dir: filepath.Join(dir, "runner"), DB: f.db, Models: models, Idle: func() bool { return f.idle }, Logger: func(string) {}})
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
	if err := f.runner.RunOnce(context.Background(), noTools{}); err != nil {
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

func TestEachMessageIsReviewedOnceAndAFailureIsRepeated(t *testing.T) {
	f := newFixture(t)
	if err := f.runner.Configure(Settings{Enabled: true, Model: "direct:openai-compatible/fake", IntervalMS: 1000, OnlyWhenIdle: true}); err != nil {
		t.Fatal(err)
	}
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
	runs := f.run(t)
	if len(runs) != 2 || runs[0].Status != "completed" || runs[0].EventCount != 1 || runs[0].Turn.TotalTokens != 5 {
		t.Fatalf("runs = %+v", runs)
	}
	prompt := f.prompts[attempts]
	if !strings.Contains(prompt, "Remember the tabs rule") || strings.Contains(prompt, "assistant words") {
		t.Fatalf("prompt = %s", prompt)
	}
	if runs := f.run(t); len(runs) != 2 {
		t.Fatalf("a processed message was reviewed again: %+v", runs)
	}
}
