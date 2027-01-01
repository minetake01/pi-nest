package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/prompt"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// assertExtends fails unless a request begins with all of the one before it.
func assertExtends(t *testing.T, before, after model.Request) {
	t.Helper()
	front := func(request model.Request) string {
		data, _ := json.Marshal([]any{request.System, request.Tools})
		return string(data)
	}
	if front(before) != front(after) {
		t.Errorf("what stands before the conversation changed\nfrom %s\n  to %s", front(before), front(after))
	}
	if len(after.Messages) < len(before.Messages) {
		t.Fatalf("%d messages became %d", len(before.Messages), len(after.Messages))
	}
	if was, is := allText(before.Messages), allText(after.Messages[:len(before.Messages)]); was != is {
		t.Errorf("earlier messages changed\nfrom %s\n  to %s", was, is)
	}
}

func placed(folder, rules, skills string) []prompt.Section {
	return []prompt.Section{
		{Kind: prompt.SectionBase, Text: "Be useful."},
		{Kind: prompt.SectionBase, Text: "Working directory: " + folder},
		{Kind: prompt.SectionInstructions, Name: folder + "/AGENTS.md", Text: "<project_instructions path=\"" + folder + "/AGENTS.md\">\n" + rules + "\n</project_instructions>"},
		{Kind: prompt.SectionSkills, Text: "Skills are instructions for particular kinds of work.\n" + skills},
	}
}

func TestWhatChangesIsToldAtTheEndAndNeverChangesThePrefix(t *testing.T) {
	client := &scriptedClient{}
	registry := tools.NewRegistry(definedTool{name: "read"}, definedTool{name: "old"})
	registry.Register(tools.RelayTool{Tools: registry})
	agent, sessions, snapshots := newTestAgentWith(t, client, nil, registry, nil)
	now := placed("/a", "rule one", "- x")
	agent.options.Instructions = func(*Session) []prompt.Section { return now }
	if err := sessions.Save(NewSession("s", "n", t.TempDir(), nil, testModel)); err != nil {
		t.Fatal(err)
	}
	turn := func() model.Request {
		t.Helper()
		// Every turn is the first after a restart.
		session, err := sessions.Load("s")
		if err != nil {
			t.Fatal(err)
		}
		client.responses = []model.Response{textResponse(testModel, "ok")}
		if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
			t.Fatal(err)
		}
		return client.requests[len(client.requests)-1]
	}
	first := turn()
	same := turn()
	assertExtends(t, first, same)
	if len(same.Messages) != 3 {
		t.Fatalf("nothing changed, but the model was given %s", allText(same.Messages))
	}

	now = placed("/b", "rule two", "- y")
	registry.Remove("old")
	registry.Register(definedTool{name: "new"})
	moved := turn()
	assertExtends(t, same, moved)
	note := moved.Messages[len(moved.Messages)-2]
	if note.Origin != model.OriginChange || moved.Messages[len(moved.Messages)-1].Content[0].Text != "go" {
		t.Fatalf("messages = %s", allText(moved.Messages))
	}
	text := note.Content[0].Text
	for _, want := range []string{
		NotTheUser, "moved this conversation", "from /b", "- /a/AGENTS.md", "rule two", "- y",
		"Call them with " + tools.RelayName, `<tool name="new">`, "not available any more: old.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Be useful.") || strings.Contains(text, "rule one") {
		t.Errorf("the note repeats what did not change:\n%s", text)
	}

	after := turn()
	assertExtends(t, moved, after)
	if len(after.Messages) != len(moved.Messages)+2 {
		t.Errorf("the change was told twice: %s", allText(after.Messages))
	}

	session, err := sessions.Load("s")
	if err != nil {
		t.Fatal(err)
	}
	client.responses = []model.Response{textResponse(testModel, "SUMMARY")}
	if err := agent.Compact(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	assertExtends(t, after, client.requests[len(client.requests)-1])
	anew := turn()
	if anew.System != prompt.Join(now) || len(anew.Tools) != 3 || len(anew.Messages) != 2 {
		t.Errorf("after the compaction the context is %+v", anew)
	}
	assertCallsAreRecorded(t, client.requests, recordedCalls(t, sessions, snapshots, "s"))
}

func TestASessionFromBeforeOpeningsWereKeptGoesOnWithWhatItSent(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{textResponse(testModel, "one"), textResponse(testModel, "two")}}
	registry := tools.NewRegistry(definedTool{name: "read"})
	agent, _, _ := newTestAgentWith(t, client, nil, registry, nil)
	now := placed("/a", "rule one", "- x")
	agent.options.Instructions = func(*Session) []prompt.Section { return now }
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	session.Opening, session.Told = "", ""
	now = placed("/a", "rule two", "- x")
	registry.Register(tools.RelayTool{Tools: registry})
	registry.Register(definedTool{name: "new"})
	if _, err := agent.RunTurn(context.Background(), session, say("on")); err != nil {
		t.Fatal(err)
	}
	assertExtends(t, client.requests[0], client.requests[1])
	text := client.requests[1].Messages[2].Content[0].Text
	if !strings.Contains(text, "rule two") || !strings.Contains(text, "cannot call them yet: new.") || strings.Contains(text, "list of skills") || strings.Contains(text, "moved") {
		t.Errorf("the model was told:\n%s", text)
	}
}

type brokenTool struct{ pictureTool }

func (brokenTool) Execute(context.Context, json.RawMessage, *tools.Environment) (tools.Result, error) {
	return tools.Result{Text: "a\xff\xfeb"}, nil
}

func TestBrokenTextIsTheSameAfterARestart(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{toolCall("call-1"), textResponse(testModel, "one"), textResponse(testModel, "two")}}
	agent, sessions, _ := newTestAgentWith(t, client, nil, tools.NewRegistry(brokenTool{}), nil)
	if _, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), say("go")); err != nil {
		t.Fatal(err)
	}
	session, err := sessions.Load("s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.RunTurn(context.Background(), session, say("on")); err != nil {
		t.Fatal(err)
	}
	assertExtends(t, client.requests[1], client.requests[2])
}
