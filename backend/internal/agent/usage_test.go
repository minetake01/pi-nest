package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/prompt"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
	"github.com/minetake01/pi-nest/backend/internal/skills"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// definedTool takes 2 tokens: 1 for each of its empty texts.
type definedTool struct {
	pictureTool
	name, server string
}

func (d definedTool) Name() string { return d.name }
func (d definedTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: d.name, Server: d.server, Parameters: json.RawMessage(`{}`)}
}

var usageSections = []prompt.Section{
	{Kind: prompt.SectionBase, Text: "abcd"},
	{Kind: prompt.SectionBase, Text: "abcd"},
	{Kind: prompt.SectionInstructions, Name: "/AGENTS.md", Text: "abcd"},
	{Kind: prompt.SectionInstructions, Name: "/p/AGENTS.md", Text: "abcdefgh"},
	{Kind: prompt.SectionSkills, Text: "abcd"},
}

func usageAgent(t *testing.T, limits *model.Capabilities) *Agent {
	registry := tools.NewRegistry(definedTool{name: "read"}, definedTool{name: "memory_search"},
		definedTool{name: "mcp__a__x", server: "a"}, definedTool{name: "mcp__a__y", server: "a"}, definedTool{name: "mcp__b__x", server: "b"})
	agent, _, _ := newTestAgentWith(t, &scriptedClient{}, nil, registry, nil)
	agent.options.Limits = func(model.Reference) *model.Capabilities { return limits }
	return agent
}

func usageOf(t *testing.T, agent *Agent, measured int, messages ...model.Message) ContextUsage {
	t.Helper()
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	session.Messages = messages
	session.MeasuredTokens, session.MeasuredMessages = measured, len(messages)
	usage, err := agent.Usage(session, usageSections)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, group := range usage.Groups {
		total += group.Tokens
		if items := tally(group.Items); group.Kind != UsageSummary && items.total() != group.Tokens {
			t.Errorf("the items of %s add up to %d, not %d", group.Kind, items.total(), group.Tokens)
		}
		for _, item := range group.Items {
			if parts := tally(item.Parts); len(parts) > 0 && parts.total() != item.Tokens {
				t.Errorf("the parts of %s add up to %d, not %d", item.Kind, parts.total(), item.Tokens)
			}
		}
	}
	if total != usage.Tokens {
		t.Errorf("the groups add up to %d, not %d", total, usage.Tokens)
	}
	return usage
}

func TestTheUsageSaysWhereTheContextComesFrom(t *testing.T) {
	limits := &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000}
	usage := usageOf(t, usageAgent(t, limits), 100, say("abcd"))
	if usage.Tokens != 100 || usage.Window != 1000 {
		t.Fatalf("usage = %+v", usage)
	}
	want := []UsageGroup{
		{UsageSystem, 8, []UsageItem{{Kind: "base", Tokens: 4}, {Kind: "tools", Tokens: 4}}},
		{UsageCustom, 13, []UsageItem{
			{Kind: "mcp", Name: "a", Tokens: 4}, {Kind: "instructions", Name: "/p/AGENTS.md", Tokens: 3},
			{Kind: "instructions", Name: "/AGENTS.md", Tokens: 2}, {Kind: "skills", Tokens: 2}, {Kind: "mcp", Name: "b", Tokens: 2},
		}},
		{UsageSummary, 0, []UsageItem{}},
		{UsageUser, 79, []UsageItem{{Kind: "said", Tokens: 79}}},
		{UsageAgent, 0, []UsageItem{}},
	}
	if !reflect.DeepEqual(usage.Groups, want) {
		t.Fatalf("groups = %+v", usage.Groups)
	}
}

func TestTheUsageAddsUpWhateverWasMeasured(t *testing.T) {
	note := say("abcdefgh")
	note.Origin = model.OriginAdded
	messages := []model.Message{say("abcd"), note, answer("abcdefgh"), toolResult("abcdefghijkl")}
	for _, limits := range []*model.Capabilities{nil, {}, {Tools: true, ContextWindow: 1000}} {
		agent := usageAgent(t, limits)
		for _, measured := range []int{0, 1, 5, 21, 22, 23, 997} {
			usageOf(t, agent, measured, messages...)
			usageOf(t, agent, measured)
		}
	}
	if usage := usageOf(t, usageAgent(t, nil), 100); usage.Window != 0 {
		t.Fatalf("the window of an unknown model = %d", usage.Window)
	}
}

func TestMessagesAreCountedByWhatTheyAre(t *testing.T) {
	picture := model.Image{MIMEType: "image/png", Data: []byte{1}}
	result := func(name, text string, images ...model.Image) model.Message {
		message := toolResult(text, images...)
		message.Content[0].ToolResult.Name = name
		return message
	}
	added := say("abcd")
	added.Origin = model.OriginAdded
	memory := say("Not the user:\n" + sessionmonitor.Heading + "abcd")
	memory.Origin = model.OriginAdded
	skill := say(skills.Skill{Name: "review", Dir: "/skills/review", Body: strings.Repeat("abcd", 100)}.Invoked())
	skill.Origin = model.OriginAdded
	summary := say("abcdefgh")
	summary.Origin = model.OriginSummary
	user, agent, noted, summarized := messageItems([]model.Message{
		summary,
		{Role: model.RoleUser, Content: []model.Content{model.TextContent("abcd"), model.ImageContent(picture)}},
		added, memory, skill,
		{Role: model.RoleAssistant, Content: []model.Content{{Type: model.ContentThinking, Thinking: "abcdefghijkl"}, model.TextContent("abcdefgh")}},
		toolCallMessage("read", `{"path":"a"}`),
		result("read", "abcd"), result("shell", "abcdefgh", picture), result("read", "abcd"),
	})
	if want := (tally{{Kind: "attached", Tokens: imageTokens}, {Kind: "said", Tokens: 2}}); !reflect.DeepEqual(user, want) {
		t.Errorf("user = %+v", user)
	}
	if want := (tally{
		{Kind: "result_images", Tokens: imageTokens},
		{Kind: "results", Tokens: 7, Parts: []UsageItem{{Kind: "tool", Name: "read", Tokens: 4}, {Kind: "tool", Name: "shell", Tokens: 3}}},
		{Kind: "thinking", Tokens: 4}, {Kind: "calls", Tokens: 4}, {Kind: "answers", Tokens: 3},
	}); !reflect.DeepEqual(agent, want) {
		t.Errorf("agent = %+v", agent)
	}
	remembered, loaded := textTokens(memory.Content[0].Text), textTokens(skill.Content[0].Text)
	if want := (tally{{Kind: "added", Tokens: loaded + remembered + 2, Parts: []UsageItem{
		{Kind: "skill", Tokens: loaded}, {Kind: "memory", Tokens: remembered}, {Kind: "job", Tokens: 2},
	}}}); !reflect.DeepEqual(noted, want) {
		t.Errorf("added = %+v", noted)
	}
	if summarized != 3 {
		t.Errorf("summary = %d", summarized)
	}
}

func TestMessagesSavedWithoutAnOriginAreRecognized(t *testing.T) {
	for text, want := range map[string]model.Origin{
		"The earlier conversation was replaced by the summary below to free up context.": model.OriginSummary,
		"Added automatically by PiNest, not written by the user:\nnote":                  model.OriginAdded,
		"The user loaded the skill below with /review. Follow":                           model.OriginAdded,
		"Say: Added automatically by PiNest, not written by the user:":                   "",
	} {
		if got := originOf(say(text)); got != want {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
		if got := originOf(answer(text)); got != "" {
			t.Errorf("the answer %q is %q", text, got)
		}
	}
}

func TestACompactionLeavesASummaryApartFromTheMessages(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{used(textResponse(testModel, "first"), 700), textResponse(testModel, "SUMMARY")}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{ContextWindow: 1000})
	agent.options.Supplements = func(*Session) []string { return []string{"a note"} }
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	usage := func() ContextUsage {
		t.Helper()
		// As it is saved, with the origins.
		saved, err := agent.options.Sessions.Load("s")
		if err != nil {
			t.Fatal(err)
		}
		usage, err := agent.Usage(saved, nil)
		if err != nil {
			t.Fatal(err)
		}
		return usage
	}
	before := usage()
	if kinds, _ := json.Marshal(before.Groups[0]); before.Tokens != 700 || before.Groups[2].Tokens != 0 || !strings.Contains(string(kinds), `"added"`) {
		t.Fatalf("after the turn: %+v", before)
	}
	if err := agent.Compact(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	if after := usage(); after.Tokens >= 700 || after.Groups[3].Tokens+after.Groups[4].Tokens != 0 || after.Groups[2].Tokens == 0 {
		t.Fatalf("after the compaction: %+v", after)
	}
}
