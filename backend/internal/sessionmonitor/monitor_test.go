package sessionmonitor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

func TestANoteMustNameTheMemoriesItComesFrom(t *testing.T) {
	candidates := []Candidate{{UnitID: "u1", Content: "Use pnpm, never npm."}, {UnitID: "u2", Content: "Node 26."}}
	value, err := ExtractJSONObject("```json\n{\"note\":\" pnpm on Node 26 \",\"unit_ids\":[\"u1\",\"u2\",\"u1\"]}\n```")
	if err != nil {
		t.Fatalf("ExtractJSONObject: %v", err)
	}
	plan, err := ReadNote(value, candidates)
	if err != nil || len(plan.Sources) != 2 || !strings.Contains(plan.Content, "put together by a model") || !strings.Contains(plan.Content, "\npnpm on Node 26\nSources: u1, u2 ") {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if plan, err := ReadNote(map[string]any{"note": "", "unit_ids": []any{}}, candidates); err != nil || len(plan.Sources) != 0 {
		t.Fatalf("nothing to tell = %+v, %v", plan, err)
	}
	for name, value := range map[string]map[string]any{
		"unknown memory": {"note": "x", "unit_ids": []any{"u9"}},
		"no memory":      {"note": "x", "unit_ids": []any{}},
		"no note":        {"unit_ids": []any{"u1"}},
		"too long":       {"note": strings.Repeat("長", maxNoteChars+1), "unit_ids": []any{"u1"}},
	} {
		if _, err := ReadNote(value, candidates); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
func TestDecisionInputShowsTheLatestThinkingInWholeCharacters(t *testing.T) {
	thought := strings.Repeat("考", 3000) + "latest"
	input := BuildDecisionInput(ModelContext{UserRequest: strings.Repeat("a", 3999) + "求", Thought: &thought}, nil)
	if !utf8.ValidString(input) || !strings.Contains(input, "考latest") {
		t.Fatalf("input = %q", input)
	}
}

type fakeMonitorClient struct {
	reply    string
	calls    int
	requests []model.Request
}

func (c *fakeMonitorClient) Stream(_ context.Context, request model.Request) (<-chan model.StreamEvent, error) {
	c.calls++
	c.requests = append(c.requests, request)
	channel := make(chan model.StreamEvent, 1)
	channel <- model.StreamEvent{Type: model.EventDone, Response: &model.Response{
		Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent(c.reply)}},
	}}
	close(channel)
	return channel, nil
}

func TestAMemoryGivenInAnEarlierTurnIsNotGivenAgain(t *testing.T) {
	reply, _ := json.Marshal(map[string]any{"note": "Build for arm64.", "unit_ids": []any{"u2"}})
	client := &fakeMonitorClient{reply: string(reply)}
	given := []string{"u1"}
	delivered := make(chan Delivery, 1)
	queries, limit := 0, 0
	monitor := New(Options{
		Config:        Config{Type: "llm", Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}, Interval: time.Hour},
		ClientFor:     func(context.Context, model.Reference) (model.Client, error) { return client, nil },
		ReadProjectID: func() *string { return nil },
		ReadTurn:      func() (string, []ToolUse) { return "thinking about arm64", nil },
		QueryMemory: func(_ context.Context, _ *string, _ string, want int) ([]Candidate, error) {
			queries++
			limit = want
			return []Candidate{
				{UnitID: "u1", StatedAt: "2026-01-02T03:04:05Z", Content: "Use pnpm, never npm."},
				{UnitID: "u2", StatedAt: "2026-01-03T03:04:05Z", Content: "Build for arm64."},
			}, nil
		},
		Delivered: func() []string { return given },
		Deliver: func(delivery Delivery) bool {
			delivered <- delivery
			return true
		},
	})
	defer monitor.Close()
	monitor.StartTurn("fix the build")
	select {
	case delivery := <-delivered:
		if len(delivery.UnitIDs) != 1 || delivery.UnitIDs[0] != "u2" {
			t.Fatalf("unit ids = %v", delivery.UnitIDs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("monitor did not deliver")
	}
	if queries != 1 || limit != candidateLimit+1 {
		t.Fatalf("queries = %d, limit = %d", queries, limit)
	}
	candidates := client.requests[0].Messages[0].Content[0].Text
	if strings.Contains(candidates, `"unit_id":"u1"`) || !strings.Contains(candidates, `"unit_id":"u2"`) {
		t.Fatalf("candidates = %s", candidates)
	}
}

func TestAChatModelWritesTheNote(t *testing.T) {
	reply, _ := json.Marshal(map[string]any{"note": "This repository uses pnpm.", "unit_ids": []any{"u1"}})
	client := &fakeMonitorClient{reply: string(reply)}
	delivered := make(chan Delivery, 1)
	monitor := New(Options{
		Config:        Config{Type: "llm", Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}, Interval: time.Hour},
		ClientFor:     func(context.Context, model.Reference) (model.Client, error) { return client, nil },
		ReadProjectID: func() *string { return nil },
		ReadTurn:      func() (string, []ToolUse) { return "I should run the linter", []ToolUse{{Name: "shell"}} },
		QueryMemory: func(_ context.Context, projectID *string, query string, limit int) ([]Candidate, error) {
			if projectID != nil || !strings.Contains(query, "linter") {
				t.Errorf("unexpected query %q for %v", query, projectID)
			}
			return []Candidate{{UnitID: "u1", Content: "Use pnpm, never npm."}}, nil
		},
		Deliver: func(delivery Delivery) bool {
			delivered <- delivery
			return true
		},
	})
	defer monitor.Close()
	if id := monitor.StartTurn("fix the build"); id == 0 {
		t.Fatal("StartTurn returned 0")
	}
	select {
	case delivery := <-delivered:
		if !strings.Contains(delivery.Content, "This repository uses pnpm.") {
			t.Fatalf("delivered = %q", delivery.Content)
		}
		if delivery.Phase != PhaseInitial || delivery.ModelType != "llm" || delivery.Model != "direct:openai/monitor" {
			t.Fatalf("delivery = %+v", delivery)
		}
		if len(delivery.UnitIDs) != 1 || delivery.UnitIDs[0] != "u1" {
			t.Fatalf("unit ids = %v", delivery.UnitIDs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("monitor did not deliver")
	}
	monitor.EndTurn()
	if client.calls != 1 {
		t.Fatalf("model calls = %d, want 1", client.calls)
	}
}

func TestADecisionModelChoosesMemoriesOneAtATime(t *testing.T) {
	project := "p1"
	delivered := make(chan Delivery, 1)
	var asked []model.DecisionQuestion
	monitor := New(Options{
		Config:        Config{Type: "decision", Model: model.Reference{Backend: model.BackendSidecar, Provider: "codex", Model: "judge-model"}, Interval: time.Hour},
		ReadProjectID: func() *string { return &project },
		ReadTurn:      func() (string, []ToolUse) { return "thinking about the build", nil },
		QueryMemory: func(context.Context, *string, string, int) ([]Candidate, error) {
			return []Candidate{
				{UnitID: "u1", StatedAt: "2026-01-02T03:04:05Z", Content: "Use pnpm, never npm."},
				{UnitID: "u2", StatedAt: "2026-01-03T03:04:05Z", Content: "The icon is blue."},
				{UnitID: "u3", StatedAt: "2026-01-04T03:04:05Z", Content: "Build for arm64."},
			}, nil
		},
		Choose: func(_ context.Context, _ model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, error) {
			asked = append(asked, question)
			return model.DecisionAnswer{Choice: []string{"m1", "m2", "none"}[len(asked)-1]}, nil
		},
		Deliver: func(delivery Delivery) bool {
			delivered <- delivery
			return true
		},
	})
	defer monitor.Close()
	monitor.StartTurn("fix the build")
	select {
	case delivery := <-delivered:
		if !strings.Contains(delivery.Content, "- Use pnpm, never npm. (said 2026-01-02)\n- Build for arm64. (said 2026-01-04)\nSources: u1, u3 ") {
			t.Fatalf("delivered = %q", delivery.Content)
		}
		if delivery.ModelType != "decision" {
			t.Fatalf("delivery = %+v", delivery)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("decision monitor did not deliver")
	}
	if len(asked) != 3 || len(asked[1].Choices) != 3 || !strings.Contains(asked[1].Input, "ALREADY GIVEN:\n- Use pnpm, never npm.") {
		t.Fatalf("asked = %+v", asked)
	}
}
