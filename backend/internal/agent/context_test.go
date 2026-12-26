package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

var testModel = model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}

func say(text string) model.Message {
	return model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}}
}

func used(response model.Response, tokens int) model.Response {
	response.Usage.TotalTokens = tokens
	return response
}

func toolCall(id string) model.Response {
	return model.Response{Model: testModel, StopReason: model.StopToolUse, Message: model.Message{
		Role: model.RoleAssistant, Content: []model.Content{model.ToolCallContent(model.ToolCall{ID: id, Name: "picture", Arguments: json.RawMessage(`{}`)})},
	}}
}

type pictureTool struct{}

func (pictureTool) Name() string { return "picture" }
func (pictureTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "picture", Parameters: json.RawMessage(`{}`)}
}
func (pictureTool) Execute(context.Context, json.RawMessage, *tools.Environment) (tools.Result, error) {
	return tools.Result{Text: "a chart", Images: []model.Image{{MIMEType: "image/png", Data: []byte{1}}}}, nil
}

func limitedAgent(t *testing.T, client *scriptedClient, sink Sink, limits *model.Capabilities) *Agent {
	agent, _, _ := newTestAgentWith(t, client, sink, tools.NewRegistry(pictureTool{}), nil)
	agent.options.Limits = func(model.Reference) *model.Capabilities { return limits }
	return agent
}

func allText(messages []model.Message) string {
	data, _ := json.Marshal(messages)
	return string(data)
}

func TestAFullContextIsCompactedInTheMiddleOfATurn(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850), textResponse(testModel, "SUMMARY"), textResponse(testModel, "finished"),
	}}
	sink := &recordingSink{}
	agent := limitedAgent(t, client, sink, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("original request")); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 3 {
		t.Fatalf("model calls = %d", len(client.requests))
	}
	next := allText(client.requests[2].Messages)
	if !strings.Contains(next, "SUMMARY") || strings.Contains(next, "original request") {
		t.Fatalf("request after compaction = %s", next)
	}
	if !strings.Contains(allText(session.Messages), "original request") {
		t.Fatal("compaction removed history")
	}
	for _, event := range sink.events {
		if event.Kind == EventCompaction && event.Text == "SUMMARY" {
			return
		}
	}
	t.Fatal("the compaction was not recorded")
}

func TestTheMessageThatTriggersCompactionIsKeptWordForWord(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		used(textResponse(testModel, "first"), 900), textResponse(testModel, "SUMMARY"), textResponse(testModel, "second"),
	}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	for _, text := range []string{"one", "exact new wish"} {
		if _, err := agent.RunTurn(context.Background(), session, say(text)); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(allText(client.requests[1].Messages), "exact new wish") {
		t.Fatal("the new message went into the summary")
	}
	last := client.requests[2].Messages
	if len(last) != 2 || last[1].Content[0].Text != "exact new wish" {
		t.Fatalf("request after compaction = %s", allText(last))
	}
}

func TestAnUnknownContextLengthIsNeverCompactedAutomatically(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{used(toolCall("call-1"), 10_000_000), textResponse(testModel, "done")}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true})
	if _, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), say("go")); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 2 {
		t.Fatalf("model calls = %d", len(client.requests))
	}
}

func toolCallMessage(name, args string) model.Message {
	return model.Message{Role: model.RoleAssistant, Content: []model.Content{
		model.ToolCallContent(model.ToolCall{ID: "call-x", Name: name, Arguments: json.RawMessage(args)}),
	}}
}

func TestKeptWindowKeepsPairsTogether(t *testing.T) {
	messages := []model.Message{
		say("old"),
		toolCallMessage("read", `{"path":"a.txt"}`),
		{Role: model.RoleTool, Content: []model.Content{model.ToolResultContent(model.ToolResult{ToolCallID: "call-x"})}},
	}
	keep := new(Agent).keptWindow(messages)
	callKept, resultKept := keep <= 1, keep <= 2
	if callKept != resultKept {
		t.Fatalf("the cut at %d separates the call from its result", keep)
	}
}

func TestKeptWindowKeepsThePersonsWords(t *testing.T) {
	messages := []model.Message{say("old work"), {Role: model.RoleAssistant, Content: []model.Content{model.TextContent("an answer")}}, say("exact new wish")}
	if keep := new(Agent).keptWindow(messages); keep != 2 {
		t.Fatalf("the cut at %d leaves the person's words to the summary", keep)
	}
}

func TestASummaryKeepsItsStructureAndTheFileLists(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850),
		textResponse(testModel, "## Goal\nbuild it"),
		textResponse(testModel, "finished"),
	}}
	sink := &recordingSink{}
	agent := limitedAgent(t, client, sink, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	session.Messages = append(session.Messages, say("earlier"), toolCallMessage("read", `{"path":"a.txt"}`))
	if _, err := agent.RunTurn(context.Background(), session, say("original request")); err != nil {
		t.Fatal(err)
	}
	summaryRequest := client.requests[1]
	instruction := summaryRequest.Messages[len(summaryRequest.Messages)-1].Content[0].Text
	if !strings.Contains(instruction, "## Goal") || !strings.Contains(instruction, "do not call tools") {
		t.Fatalf("the summary was asked for in no structured shape: %s", instruction)
	}
	for _, event := range sink.events {
		if event.Kind == EventCompaction {
			if !strings.Contains(event.Text, "<read-files>\na.txt\n</read-files>") {
				t.Fatalf("the summary carries no file list: %s", event.Text)
			}
			return
		}
	}
	t.Fatal("the compaction was not recorded")
}

func TestASummaryThatTriesToCallAToolFails(t *testing.T) {
	calling := model.Response{Model: testModel, StopReason: model.StopToolUse, Message: model.Message{
		Role: model.RoleAssistant, Content: []model.Content{model.ToolCallContent(model.ToolCall{ID: "s1", Name: "picture", Arguments: json.RawMessage(`{}`)})},
	}}
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850),
		used(calling, 100),
	}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err == nil {
		t.Fatal("a summary that calls a tool became a checkpoint")
	}
}

func TestACutSummaryIsNotACheckpoint(t *testing.T) {
	cut := textResponse(testModel, "half a summary")
	cut.StopReason = model.StopMaxTokens
	client := &scriptedClient{responses: []model.Response{
		used(toolCall("call-1"), 850),
		used(cut, 100),
	}}
	agent := limitedAgent(t, client, nil, &model.Capabilities{Tools: true, Images: true, ContextWindow: 1000})
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err == nil {
		t.Fatal("a summary cut at the token cap became a checkpoint")
	}
}

func TestATurnHasNoStepLimit(t *testing.T) {
	client := &scriptedClient{}
	for range 200 {
		client.responses = append(client.responses, toolCall("call"))
	}
	client.responses = append(client.responses, textResponse(testModel, "done"))
	agent := limitedAgent(t, client, nil, nil)
	if stop, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), say("go")); err != nil || stop != model.StopEndTurn {
		t.Fatalf("stop = %q, err = %v", stop, err)
	}
}

func TestARequestStaysWithinWhatTheModelCanDo(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{toolCall("call-1"), textResponse(testModel, "seen"), textResponse(testModel, "blind")}}
	limits := &model.Capabilities{Tools: true, Images: true, Thinking: true, MaxOutputTokens: 77}
	agent := limitedAgent(t, client, nil, limits)
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	session.ThinkingLevel = "high"
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	seen := client.requests[1]
	if seen.MaxOutputTokens != 77 || seen.ThinkingLevel != "high" || len(seen.Tools) != 1 || len(seen.Messages[2].Content[0].ToolResult.Images) != 1 {
		t.Fatalf("request = %+v", seen)
	}

	*limits = model.Capabilities{}
	if _, err := agent.RunTurn(context.Background(), session, say("again")); err != nil {
		t.Fatal(err)
	}
	blind := client.requests[2]
	result := blind.Messages[2].Content[0].ToolResult
	if blind.ThinkingLevel != "" || len(blind.Tools) != 0 || len(result.Images) != 0 || !strings.Contains(result.Text, "cannot see images") {
		t.Fatalf("request = %+v, result = %+v", blind, result)
	}
	picture := model.Message{Content: []model.Content{model.ImageContent(model.Image{MIMEType: "image/png", Data: []byte{1}})}}
	if _, err := agent.RunTurn(context.Background(), session, picture); err == nil {
		t.Fatal("an image was sent to a model that cannot see it")
	}
}
