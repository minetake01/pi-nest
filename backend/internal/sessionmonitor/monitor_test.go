package sessionmonitor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pod-harness/backend/internal/model"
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

const usePnpm, buildArm = "Use pnpm, never npm.", "Build for arm64."

// watched is a turn with a monitor, whose notes arrive in delivered.
func watched(t *testing.T, options Options) (monitor *Monitor, delivered chan Delivery) {
	t.Helper()
	delivered = make(chan Delivery, 4)
	if options.Known == nil {
		options.Known = func() map[string]bool { return nil }
	}
	if options.Config.Interval == 0 {
		options.Config.Interval = time.Hour
	}
	options.Logger = func(line string) { t.Log(line) }
	options.Deliver = func(delivery Delivery) bool { delivered <- delivery; return true }
	monitor = Watch(options)
	t.Cleanup(monitor.Close)
	return monitor, delivered
}

func arrives(t *testing.T, delivered chan Delivery) Delivery {
	t.Helper()
	select {
	case delivery := <-delivered:
		return delivery
	case <-time.After(3 * time.Second):
		t.Fatal("no note was delivered")
		return Delivery{}
	}
}

func answers(note string, ids ...string) *model.Response {
	reply, _ := json.Marshal(map[string]any{"note": note, "unit_ids": ids})
	return &model.Response{Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent(string(reply))}}}
}

func TestAMemoryGivenInAnEarlierTurnIsNotGivenAgain(t *testing.T) {
	limit, asked := 0, ""
	_, delivered := watched(t, Options{
		Config: Config{Type: "llm", Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}},
		Prompt: "fix the build",
		Ask: func(_ context.Context, request model.Request) (*model.Response, error) {
			asked = request.Messages[0].Content[0].Text
			return answers(buildArm, "u2"), nil
		},
		QueryMemory: func(_ context.Context, _ string, want int) ([]Candidate, error) {
			limit = want
			return []Candidate{{UnitID: "u1", Content: usePnpm}, {UnitID: "u2", Content: buildArm}}, nil
		},
		Known: func() map[string]bool { return map[string]bool{"u1": true} },
	})
	delivery := arrives(t, delivered)
	if len(delivery.UnitIDs) != 1 || delivery.UnitIDs[0] != "u2" || limit != candidateLimit+1 {
		t.Fatalf("delivery = %+v, limit = %d", delivery, limit)
	}
	if strings.Contains(asked, `"unit_id":"u1"`) || !strings.Contains(asked, `"unit_id":"u2"`) {
		t.Fatalf("asked = %s", asked)
	}
}

func TestWhatTheAgentLooksUpMeanwhileIsNotGiven(t *testing.T) {
	known := make(chan map[string]bool, 2)
	known <- nil
	known <- map[string]bool{"u1": true}
	_, delivered := watched(t, Options{
		Config: Config{Type: "llm", Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}},
		Prompt: "fix the build",
		Ask: func(context.Context, model.Request) (*model.Response, error) {
			return answers(usePnpm, "u1"), nil
		},
		QueryMemory: func(context.Context, string, int) ([]Candidate, error) {
			return []Candidate{{UnitID: "u1", Content: usePnpm}}, nil
		},
		Known: func() map[string]bool { return <-known },
	})
	select {
	case delivery := <-delivered:
		t.Fatalf("delivery = %+v", delivery)
	case <-time.After(100 * time.Millisecond):
	}
	if len(known) != 0 {
		t.Fatal("the monitor did not check again")
	}
}

func TestAChatModelWritesTheNote(t *testing.T) {
	_, delivered := watched(t, Options{
		Config: Config{Type: "llm", Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}},
		Prompt: "fix the build",
		Ask: func(context.Context, model.Request) (*model.Response, error) {
			return answers("This repository uses pnpm.", "u1"), nil
		},
		QueryMemory: func(_ context.Context, query string, _ int) ([]Candidate, error) {
			if query != "fix the build" {
				t.Errorf("query = %q", query)
			}
			return []Candidate{{UnitID: "u1", Content: usePnpm}}, nil
		},
	})
	delivery := arrives(t, delivered)
	if !strings.Contains(delivery.Content, "This repository uses pnpm.") || len(delivery.UnitIDs) != 1 || delivery.UnitIDs[0] != "u1" ||
		delivery.Phase != PhaseInitial || delivery.ModelType != "llm" || delivery.Model != "direct:openai/monitor" {
		t.Fatalf("delivery = %+v", delivery)
	}
}

func TestADecisionModelChoosesMemoriesOneAtATime(t *testing.T) {
	var asked []model.DecisionQuestion
	_, delivered := watched(t, Options{
		Config: Config{Type: "decision", Model: model.Reference{Backend: model.BackendSidecar, Provider: "codex", Model: "judge-model"}},
		Prompt: "fix the build",
		QueryMemory: func(context.Context, string, int) ([]Candidate, error) {
			return []Candidate{
				{UnitID: "u1", StatedAt: "2026-01-02T03:04:05Z", Content: usePnpm},
				{UnitID: "u2", StatedAt: "2026-01-03T03:04:05Z", Content: "The icon is blue."},
				{UnitID: "u3", StatedAt: "2026-01-04T03:04:05Z", Content: buildArm},
			}, nil
		},
		Choose: func(_ context.Context, _ model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, error) {
			asked = append(asked, question)
			return model.DecisionAnswer{Choice: []string{"m1", "m2", "none"}[len(asked)-1]}, nil
		},
	})
	delivery := arrives(t, delivered)
	if delivery.ModelType != "decision" || !strings.Contains(delivery.Content, "- "+usePnpm+" (said 2026-01-02)\n- "+buildArm+" (said 2026-01-04)\nSources: u1, u3 ") {
		t.Fatalf("delivery = %+v", delivery)
	}
	if len(asked) != 3 || len(asked[1].Choices) != 3 || !strings.Contains(asked[1].Input, "ALREADY GIVEN:\n- "+usePnpm) {
		t.Fatalf("asked = %+v", asked)
	}
}

type refusal struct{}

func (refusal) Error() string { return "Invalid image dimensions." }
func (refusal) Code() int     { return 400 }

func TestTheModelIsShownTheImagesOfTheRequest(t *testing.T) {
	picture := model.Image{MIMEType: "image/png", Data: []byte("abc")}
	options := func(kind string, refuses bool, count *int, seen *[]string) Options {
		look := func(text string, images []model.Image) error {
			*seen = append(*seen, text)
			*count += len(images)
			if refuses && len(images) > 0 {
				return refusal{}
			}
			return nil
		}
		return Options{
			Config: Config{Type: kind, Model: model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "monitor"}},
			Prompt: "make this one",
			Images: func(context.Context) []model.Image { return []model.Image{picture} },
			QueryMemory: func(context.Context, string, int) ([]Candidate, error) {
				return []Candidate{{UnitID: "u1", Content: usePnpm}}, nil
			},
			Ask: func(_ context.Context, request model.Request) (*model.Response, error) {
				text, images := "", []model.Image{}
				for _, part := range request.Messages[0].Content {
					text += part.Text
					if part.Image != nil {
						images = append(images, *part.Image)
					}
				}
				return answers(usePnpm, "u1"), look(text, images)
			},
			Choose: func(_ context.Context, _ model.Reference, question model.DecisionQuestion) (model.DecisionAnswer, error) {
				return model.DecisionAnswer{Choice: "m1"}, look(question.Input, question.Images)
			},
		}
	}
	for _, kind := range []string{"llm", "decision"} {
		for _, refuses := range []bool{false, true} {
			count, seen := 0, []string{}
			_, delivered := watched(t, options(kind, refuses, &count, &seen))
			arrives(t, delivered)
			// After a refusal the text goes alone, and says nothing of an image.
			calls := 1
			if refuses {
				calls = 2
			}
			if count != 1 || len(seen) != calls || !strings.Contains(seen[0], "The image attached to") || (refuses && strings.Contains(seen[1], "The image attached to")) {
				t.Errorf("%s, refuses %t: %d image(s), seen = %q", kind, refuses, count, seen)
			}
		}
	}
}

func TestTheSearchIsForWhatTheTurnIsAboutNow(t *testing.T) {
	thought := "old " + strings.Repeat("考", thoughtSearched) + " latest"
	tools := []ToolUse{{Name: "read", Title: "main.go"}}
	query := searchQuery(ModelContext{UserRequest: "fix  the build", Thought: &thought, RecentTools: tools})
	if !strings.HasPrefix(query, "fix the build 考") || !strings.HasSuffix(query, " latest") || strings.Contains(query, "old") || strings.Contains(query, "main.go") {
		t.Fatalf("query = %q", query)
	}
	if query := searchQuery(ModelContext{RecentTools: tools}); query != "read main.go" {
		t.Fatalf("query without words = %q", query)
	}
}

func TestTheMonitorLooksAgainOnlyWhenTheTurnWentOn(t *testing.T) {
	queries := make(chan string, 8)
	monitor, _ := watched(t, Options{
		// Without a prompt, as when a turn goes on by itself.
		Config: Config{Interval: 5 * time.Millisecond},
		QueryMemory: func(_ context.Context, query string, _ int) ([]Candidate, error) {
			queries <- query
			return nil, nil
		},
	})
	quiet := func() {
		t.Helper()
		select {
		case query := <-queries:
			t.Fatalf("looked for %q", query)
		case <-time.After(50 * time.Millisecond):
		}
	}
	quiet()
	monitor.Used(ToolUse{Name: "bash", Title: "make"})
	if query := <-queries; query != "bash make" {
		t.Fatalf("query = %q", query)
	}
	quiet()
	monitor.Close()
	monitor.Thought("more")
	quiet()
}
