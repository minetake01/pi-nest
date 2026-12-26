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

func TestValidateExtractionPlanRequiresExactSubstring(t *testing.T) {
	candidates := []Candidate{{UnitID: "u1", Scope: "project:p1", Content: "Always run the linter before committing."}}
	valid, err := ExtractJSONObject("```json\n{\"excerpts\":[{\"unit_id\":\"u1\",\"quote\":\"Always run the linter before committing.\"}]}\n```")
	if err != nil {
		t.Fatalf("ExtractJSONObject: %v", err)
	}
	plan, err := ValidateExtractionPlan(valid, candidates)
	if err != nil || len(plan.Selections) != 1 {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	if _, err := ValidateExtractionPlan(map[string]any{
		"excerpts": []any{map[string]any{"unit_id": "u1", "quote": "Always run tests."}},
	}, candidates); err == nil {
		t.Fatal("accepted a quote that is not an exact substring")
	}
	if _, err := ValidateExtractionPlan(map[string]any{
		"excerpts": []any{map[string]any{"unit_id": "u9", "quote": "x"}},
	}, candidates); err == nil {
		t.Fatal("accepted a unit that was not a candidate")
	}
}

func TestRenderSupplementOnlyUsesVerifiedMemoryText(t *testing.T) {
	candidates := []Candidate{{UnitID: "u1", Scope: "project:p1", Content: "Use pnpm, never npm."}}
	content, err := RenderSupplement([]Selection{{UnitID: "u1", Quote: "Use pnpm, never npm."}}, candidates)
	if err != nil {
		t.Fatalf("RenderSupplement: %v", err)
	}
	if !strings.Contains(content, "[PiNest Memory]") || !strings.Contains(content, "- Use pnpm, never npm.") || !strings.Contains(content, "Sources: u1") {
		t.Fatalf("content = %q", content)
	}
	if _, err := RenderSupplement([]Selection{{UnitID: "u1", Quote: "Use yarn."}}, candidates); err == nil {
		t.Fatal("rendered an unverified quote")
	}
}

func TestDecisionInputShowsTheLatestThinkingInWholeCharacters(t *testing.T) {
	thought := strings.Repeat("考", 3000) + "latest"
	input := BuildDecisionInput(ModelContext{UserRequest: strings.Repeat("a", 3999) + "求", Thought: &thought})
	if !utf8.ValidString(input) || !strings.Contains(input, "考latest") {
		t.Fatalf("input = %q", input)
	}
}

type fakeMonitorClient struct {
	reply string
	calls int
}

func (c *fakeMonitorClient) Stream(_ context.Context, _ model.Request) (<-chan model.StreamEvent, error) {
	c.calls++
	channel := make(chan model.StreamEvent, 1)
	channel <- model.StreamEvent{Type: model.EventDone, Response: &model.Response{
		Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent(c.reply)}},
	}}
	close(channel)
	return channel, nil
}

func TestMonitorDeliversGroundedSupplementOnce(t *testing.T) {
	reply, _ := json.Marshal(map[string]any{"excerpts": []any{map[string]any{"unit_id": "u1", "quote": "Use pnpm, never npm."}}})
	client := &fakeMonitorClient{reply: string(reply)}
	project := "p1"
	delivered := make(chan Delivery, 1)
	monitor := New(Options{
		Config:        Config{Type: "llm", Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}, Interval: time.Hour},
		ClientFor:     func(context.Context, model.Reference) (model.Client, error) { return client, nil },
		ReadProjectID: func() *string { return &project },
		ReadTurn:      func() (string, []ToolUse) { return "I should run the linter", []ToolUse{{Name: "shell"}} },
		QueryMemory: func(_ context.Context, projectID, query string, limit int) ([]Candidate, error) {
			if projectID != "p1" || !strings.Contains(query, "linter") {
				t.Fatalf("unexpected query %q for %q", query, projectID)
			}
			return []Candidate{{UnitID: "u1", Scope: "project:p1", Content: "Use pnpm, never npm."}}, nil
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
		if !strings.Contains(delivery.Content, "- Use pnpm, never npm.") {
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

func TestMonitorDecisionTypeSelectsCandidate(t *testing.T) {
	project := "p1"
	delivered := make(chan Delivery, 1)
	var asked model.DecisionQuestion
	monitor := New(Options{
		Config:        Config{Type: "decision", Model: model.Reference{Backend: model.BackendSidecar, Provider: "codex", Model: "judge-model"}, Interval: time.Hour},
		ReadProjectID: func() *string { return &project },
		ReadTurn:      func() (string, []ToolUse) { return "thinking about the build", nil },
		QueryMemory: func(context.Context, string, string, int) ([]Candidate, error) {
			return []Candidate{{UnitID: "u1", Scope: "project:p1", Content: "Use pnpm, never npm."}}, nil
		},
		Choose: func(_ context.Context, _ model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, error) {
			asked = question
			confidence := 0.8
			return model.DecisionAnswer{Choice: "m1", Confidence: &confidence}, nil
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
		if !strings.Contains(delivery.Content, "- Use pnpm, never npm.") {
			t.Fatalf("delivered = %q", delivery.Content)
		}
		if delivery.ModelType != "decision" || delivery.Confidence == nil {
			t.Fatalf("delivery = %+v", delivery)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("decision monitor did not deliver")
	}
	input := asked.Input
	if !strings.Contains(input, "CANDIDATE MEMORY") || !strings.Contains(input, "Use pnpm, never npm.") {
		t.Fatalf("decision input = %q", input)
	}
}
