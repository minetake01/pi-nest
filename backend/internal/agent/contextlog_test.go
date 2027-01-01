package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/prompt"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// recordedCalls rebuilds from the log what each model call was given.
func recordedCalls(t *testing.T, sessions *SessionStore, snapshots *snapshot.Store, sessionID string) []model.Request {
	t.Helper()
	records, err := sessions.ReadContext(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	read := func(digest snapshot.Digest, value any) {
		data, err := snapshots.Get(digest)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, value); err != nil {
			t.Fatal(err)
		}
	}
	var calls []model.Request
	for index, record := range records {
		if record.Kind != ContextCall {
			continue
		}
		state, err := replayContext(records[:index])
		if err != nil {
			t.Fatal(err)
		}
		request := model.Request{
			Model: record.Call.Model, SessionID: sessionID, ThinkingLevel: record.Call.ThinkingLevel,
			MaxOutputTokens: record.Call.MaxOutputTokens, Temperature: record.Call.Temperature,
			Messages: make([]model.Message, len(state.messages)),
		}
		read(state.system, &request.System)
		read(state.tools, &request.Tools)
		for at, digest := range state.messages {
			read(digest, &request.Messages[at])
		}
		calls = append(calls, request)
	}
	return calls
}

func assertCallsAreRecorded(t *testing.T, given, recorded []model.Request) {
	t.Helper()
	if len(recorded) != len(given) {
		t.Fatalf("recorded calls = %d, want %d", len(recorded), len(given))
	}
	for index, request := range given {
		messages := make([]model.Message, len(request.Messages))
		for at, message := range request.Messages {
			messages[at] = withStoredImages(message)
		}
		request.Messages = messages
		want, _ := json.Marshal(request)
		got, _ := json.Marshal(recorded[index])
		if string(got) != string(want) {
			t.Errorf("call %d\nrecorded %s\n   given %s", index, got, want)
		}
	}
}

func assertKinds(t *testing.T, sessions *SessionStore, sessionID string, want ...ContextKind) {
	t.Helper()
	records, err := sessions.ReadContext(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	got := []ContextKind{}
	for _, record := range records {
		got = append(got, record.Kind)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("records = %v, want %v", got, want)
	}
}

func TestACallRecordsOnlyWhatIsNewInTheContext(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{toolCall("call-1"), textResponse(testModel, "done"), textResponse(testModel, "again")}}
	agent, sessions, snapshots := newTestAgentWith(t, client, nil, tools.NewRegistry(pictureTool{}), nil)
	if _, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), say("go")); err != nil {
		t.Fatal(err)
	}
	// A restarted node goes on from what it reads back.
	session, err := sessions.Load("s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.RunTurn(context.Background(), session, say("more")); err != nil {
		t.Fatal(err)
	}
	assertKinds(t, sessions, "s",
		ContextSystem, ContextTools, ContextMessage, ContextCall, ContextResponse,
		ContextMessage, ContextCall, ContextResponse,
		ContextMessage, ContextCall, ContextResponse,
	)
	assertCallsAreRecorded(t, client.requests, recordedCalls(t, sessions, snapshots, "s"))
}

func TestEveryCallCanBeRebuiltAfterTheContextChanged(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		toolCall("call-1"), textResponse(testModel, "seen"),
		textResponse(testModel, "blind"),
		used(textResponse(testModel, "seen again"), 900),
		textResponse(testModel, "SUMMARY"), textResponse(testModel, "after"),
	}}
	agent, sessions, snapshots := newTestAgentWith(t, client, nil, tools.NewRegistry(pictureTool{}), nil)
	limits := &model.Capabilities{Tools: true, Images: true, Thinking: true, MaxOutputTokens: 77}
	agent.options.Limits = func(model.Reference) *model.Capabilities { return limits }
	system := "first instructions"
	agent.options.Instructions = func(*Session) []prompt.Section {
		return []prompt.Section{{Kind: prompt.SectionBase, Text: system}}
	}
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	session.ThinkingLevel = "high"
	turn := func(text string) {
		t.Helper()
		if _, err := agent.RunTurn(context.Background(), session, say(text)); err != nil {
			t.Fatal(err)
		}
	}
	turn("look")
	*limits = model.Capabilities{}
	system = "changed instructions"
	turn("a model without tools and images")
	*limits = model.Capabilities{Tools: true, Images: true, ContextWindow: 1000}
	turn("back to the first model")
	turn("this one compacts")

	if len(client.requests) != 6 {
		t.Fatalf("model calls = %d", len(client.requests))
	}
	assertCallsAreRecorded(t, client.requests, recordedCalls(t, sessions, snapshots, "s"))
}

func TestAFailedCallIsRecordedAndNotRepeatedByTheNext(t *testing.T) {
	client := &scriptedClient{}
	agent, sessions, snapshots := newTestAgentWith(t, client, nil, tools.NewRegistry(), nil)
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err == nil {
		t.Fatal("the call did not fail")
	}
	client.responses = []model.Response{textResponse(testModel, "done")}
	if _, err := agent.RunTurn(context.Background(), session, say("retry")); err != nil {
		t.Fatal(err)
	}
	assertKinds(t, sessions, "s",
		ContextSystem, ContextTools, ContextMessage, ContextCall,
		ContextMessage, ContextCall, ContextResponse,
	)
	assertCallsAreRecorded(t, client.requests, recordedCalls(t, sessions, snapshots, "s"))
}

func TestEveryCallCanBeRebuiltThroughRetriesAndParallelRuns(t *testing.T) {
	client := &scriptedCalls{outcomes: []callOutcome{
		fails(errors.New("the provider is overloaded")),
		callsResponse(
			model.ToolCall{ID: "call-1", Name: "peek", Arguments: json.RawMessage(`{}`)},
			model.ToolCall{ID: "call-2", Name: "peek", Arguments: []byte(`{}`)},
		),
		says("done", model.StopEndTurn),
	}}
	agent, sessions, snapshots := newTestAgentWith(t, client, nil, tools.NewRegistry(peekTool{}), nil)
	agent.options.Retry = fastRetry()
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 3 {
		t.Fatalf("model calls = %d, want 3 (a failed try, the retried batch, the answer)", len(client.requests))
	}
	// A retried call was given what the failed try was given: the log records
	// it once, so the rebuild is checked from the try that answered.
	assertCallsAreRecorded(t, client.requests[1:], recordedCalls(t, sessions, snapshots, "s"))
}

// peekTool promises its reads may run side by side.
type peekTool struct{}

func (peekTool) Name() string { return "peek" }

func (peekTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "peek", Parameters: json.RawMessage(`{}`)}
}

func (peekTool) ConcurrencySafe(json.RawMessage) bool { return true }

func (peekTool) Execute(context.Context, json.RawMessage, *tools.Environment) (tools.Result, error) {
	return tools.Result{Text: "a peek"}, nil
}
