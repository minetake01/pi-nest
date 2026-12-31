package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/shell"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

type scriptedClient struct {
	mu        sync.Mutex
	responses []model.Response
	requests  []model.Request
}

func (c *scriptedClient) Stream(_ context.Context, request model.Request) (<-chan model.StreamEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, request)
	if len(c.responses) == 0 {
		return nil, fmt.Errorf("scripted client has no response")
	}
	response := c.responses[0]
	c.responses = c.responses[1:]
	events := make(chan model.StreamEvent, 8)
	go func() {
		defer close(events)
		for _, content := range response.Message.Content {
			if content.Type == model.ContentThinking && content.Thinking != "" {
				events <- model.StreamEvent{Type: model.EventThinkingDelta, Text: content.Thinking}
			}
			if content.Type == model.ContentText && content.Text != "" {
				events <- model.StreamEvent{Type: model.EventTextDelta, Text: content.Text}
			}
			if content.Type == model.ContentToolCall && content.ToolCall != nil {
				events <- model.StreamEvent{
					Type:       model.EventToolCallStart,
					ToolCallID: content.ToolCall.ID,
					ToolName:   content.ToolCall.Name,
				}
			}
		}
		events <- model.StreamEvent{Type: model.EventDone, Response: &response}
	}()
	return events, nil
}

type recordingSink struct {
	mu      sync.Mutex
	events  []Event
	streams []StreamNotification
}

func (s *recordingSink) Record(_ context.Context, _ *Session, event Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	return nil
}

func (s *recordingSink) Stream(_ context.Context, _ *Session, notification StreamNotification) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streams = append(s.streams, notification)
	return nil
}

func newTestAgent(t *testing.T, client model.Client, sink Sink) (*Agent, *SessionStore, *snapshot.Store) {
	return newTestAgentWith(t, client, sink, tools.NewRegistry(tools.ReadTool{}, tools.WriteTool{}, tools.EditTool{}), nil)
}

func newTestAgentWith(t *testing.T, client model.Client, sink Sink, registry *tools.Registry, authorizer approval.Authorizer) (*Agent, *SessionStore, *snapshot.Store) {
	t.Helper()
	dir := t.TempDir()
	snapshots, err := snapshot.Open(filepath.Join(dir, "snapshots"))
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := OpenSessionStore(filepath.Join(dir, "sessions"), snapshots)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := NewAgent(Options{
		Sessions:  sessions,
		Snapshots: snapshots,
		Tools:     registry,
		ClientFor: func(context.Context, model.Reference) (model.Client, error) {
			return client, nil
		},
		Approval: authorizer,
		Sink:     sink,
		SystemPrompt: func(*Session) (string, error) {
			return "system prompt", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent, sessions, snapshots
}

type fakeAuthorizer struct {
	result   approval.Result
	requests []approval.Request
}

func (a *fakeAuthorizer) Authorize(_ context.Context, request approval.Request) (approval.Result, error) {
	a.requests = append(a.requests, request)
	return a.result, nil
}

func TestAgentRunsATextTurn(t *testing.T) {
	reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}
	client := &scriptedClient{responses: []model.Response{{
		Model: reference,
		Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{
			{Type: model.ContentThinking, Thinking: "reason"},
			model.TextContent("Hello"),
		}},
		Usage:      model.Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12},
		StopReason: model.StopEndTurn,
	}}}
	sink := &recordingSink{}
	agent, sessions, _ := newTestAgent(t, client, sink)
	session := NewSession("session-1", "node-1", t.TempDir(), nil, reference)
	stop, err := agent.RunTurn(context.Background(), session, model.Message{
		Role:    model.RoleUser,
		Content: []model.Content{model.TextContent("hi")},
	})
	if err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if stop != model.StopEndTurn {
		t.Fatalf("stop = %q", stop)
	}
	if session.Turn != 1 || len(session.Messages) != 2 {
		t.Fatalf("session = %+v", session)
	}
	if len(client.requests) != 1 {
		t.Fatalf("requests = %d", len(client.requests))
	}
	if client.requests[0].System != "system prompt" || len(client.requests[0].Tools) != 3 {
		t.Fatalf("request = %+v", client.requests[0])
	}
	if len(sink.events) != 4 {
		t.Fatalf("events = %+v", sink.events)
	}
	if sink.events[0].Kind != EventUserMessage || sink.events[1].Kind != EventThought || sink.events[2].Kind != EventAssistantMessage || sink.events[3].Kind != EventTurnUsage {
		t.Fatalf("event kinds = %+v", sink.events)
	}
	loaded, err := sessions.Load("session-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("loaded messages = %d", len(loaded.Messages))
	}
}

func TestAgentExecutesToolAndContinues(t *testing.T) {
	reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "a.txt"), []byte("file text"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &scriptedClient{responses: []model.Response{
		{
			Model: reference,
			Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{
				model.ToolCallContent(model.ToolCall{
					ID:        "call-1",
					Name:      "read",
					Arguments: json.RawMessage(`{"path":"a.txt"}`),
				}),
			}},
			StopReason: model.StopToolUse,
		},
		{
			Model: reference,
			Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{
				model.TextContent("done"),
			}},
			StopReason: model.StopEndTurn,
		},
	}}
	sink := &recordingSink{}
	agent, sessions, _ := newTestAgent(t, client, sink)
	session := NewSession("session-tools", "node-1", workDir, nil, reference)
	stop, err := agent.RunTurn(context.Background(), session, model.Message{
		Role:    model.RoleUser,
		Content: []model.Content{model.TextContent("read a.txt")},
	})
	if err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if stop != model.StopEndTurn {
		t.Fatalf("stop = %q", stop)
	}
	if len(client.requests) != 2 {
		t.Fatalf("requests = %d", len(client.requests))
	}
	if len(client.requests[1].Messages) != 3 {
		t.Fatalf("second request messages = %+v", client.requests[1].Messages)
	}
	last := client.requests[1].Messages[2]
	if last.Role != model.RoleTool || last.Content[0].ToolResult.Text != "file text" {
		t.Fatalf("tool result message = %+v", last)
	}
	if len(session.Messages) != 4 {
		t.Fatalf("session messages = %d", len(session.Messages))
	}
	loaded, err := sessions.Load("session-tools")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 4 || loaded.Reads == nil || len(loaded.Reads) != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}
	eventKinds := make([]EventKind, 0, len(sink.events))
	for _, event := range sink.events {
		eventKinds = append(eventKinds, event.Kind)
	}
	joined := make([]string, 0, len(eventKinds))
	for _, kind := range eventKinds {
		joined = append(joined, string(kind))
	}
	if !containsAll(joined, []string{"user_message", "tool_call", "tool_result", "assistant_message"}) {
		t.Fatalf("event kinds = %v", eventKinds)
	}
	if len(sink.streams) == 0 || !strings.Contains(streamKinds(sink.streams), "tool_update") {
		t.Fatalf("streams = %+v", sink.streams)
	}
}

func TestAgentGatesShellCommandsThroughApproval(t *testing.T) {
	shellName := shell.For(domain.HostOS(runtime.GOOS))
	if _, err := exec.LookPath(shellName); err != nil {
		t.Skipf("%s is not installed: %v", shellName, err)
	}
	shell, err := tools.NewShellTool(shellName)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		decision approval.Decision
		allowed  bool
	}{
		{name: "allow", decision: approval.DecisionAllowOnce, allowed: true},
		{name: "reject", decision: approval.DecisionRejectOnce, allowed: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}
			client := &scriptedClient{responses: []model.Response{
				{
					Model: reference,
					Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{
						model.ToolCallContent(model.ToolCall{
							ID:        "call-shell",
							Name:      shellName,
							Arguments: json.RawMessage(`{"command":"echo hi"}`),
						}),
					}},
					StopReason: model.StopToolUse,
				},
				{
					Model:      reference,
					Message:    model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent("done")}},
					StopReason: model.StopEndTurn,
				},
			}}
			sink := &recordingSink{}
			authorizer := &fakeAuthorizer{result: approval.Result{Decision: test.decision, DecidedBy: "user"}}
			agent, _, _ := newTestAgentWith(t, client, sink, tools.NewRegistry(shell), authorizer)
			session := NewSession("session-shell", "node-1", t.TempDir(), nil, reference)
			if _, err := agent.RunTurn(context.Background(), session, model.Message{
				Role:    model.RoleUser,
				Content: []model.Content{model.TextContent("run echo")},
			}); err != nil {
				t.Fatalf("RunTurn: %v", err)
			}
			if len(authorizer.requests) != 1 || authorizer.requests[0].Command != "echo hi" || authorizer.requests[0].RequestID != "call-shell" {
				t.Fatalf("approval requests = %+v", authorizer.requests)
			}
			permissionFound := false
			for _, event := range sink.events {
				if event.Kind == EventPermission {
					permissionFound = true
					if event.RequestID != "call-shell" || event.Command != "echo hi" {
						t.Fatalf("permission event = %+v", event)
					}
				}
			}
			if !permissionFound {
				t.Fatal("permission event not recorded")
			}
			toolMessage := session.Messages[2]
			if test.allowed {
				if toolMessage.Content[0].ToolResult.IsError || !strings.Contains(toolMessage.Content[0].ToolResult.Text, "hi") {
					t.Fatalf("allowed tool result = %+v", toolMessage)
				}
			} else {
				if !toolMessage.Content[0].ToolResult.IsError || !strings.Contains(toolMessage.Content[0].ToolResult.Text, "Rejected") {
					t.Fatalf("rejected tool result = %+v", toolMessage)
				}
			}
		})
	}
}

func containsAll(values []string, wanted []string) bool {
	for _, want := range wanted {
		found := false
		for _, value := range values {
			if value == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func streamKinds(values []StreamNotification) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, value.Kind)
	}
	return strings.Join(parts, ",")
}

func textResponse(reference model.Reference, text string) model.Response {
	return model.Response{Model: reference, StopReason: model.StopEndTurn, Message: model.Message{
		Role: model.RoleAssistant, Content: []model.Content{model.TextContent(text)},
	}}
}

type cancellingAuthorizer struct{ cancel context.CancelFunc }

func (a cancellingAuthorizer) Authorize(context.Context, approval.Request) (approval.Result, error) {
	a.cancel()
	return approval.Result{Decision: approval.DecisionCancelled, DecidedBy: "user"}, nil
}

func TestStoppingATurnIsNotAnErrorAndAnswersEveryToolCall(t *testing.T) {
	shell, err := tools.NewShellTool(shell.For(domain.HostOS(runtime.GOOS)))
	if err != nil {
		t.Skip(err)
	}
	reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}
	call := func(id string) model.Content {
		return model.ToolCallContent(model.ToolCall{ID: id, Name: shell.Name(), Arguments: json.RawMessage(`{"command":"exit 0"}`)})
	}
	client := &scriptedClient{responses: []model.Response{{
		Model: reference, StopReason: model.StopToolUse,
		Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{call("call-1"), call("call-2")}},
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	sink := &recordingSink{}
	agent, _, _ := newTestAgentWith(t, client, sink, tools.NewRegistry(shell), cancellingAuthorizer{cancel})
	session := NewSession("session-1", "node-1", t.TempDir(), nil, reference)
	stop, err := agent.RunTurn(ctx, session, model.Message{Content: []model.Content{model.TextContent("go")}})
	if err != nil || stop != model.StopCancelled {
		t.Fatalf("stop = %q, err = %v", stop, err)
	}
	answered := map[string]string{}
	for _, event := range sink.events {
		if event.Kind == EventToolResult {
			answered[event.ToolCallID] = event.ToolStatus
		}
	}
	if answered["call-1"] != "cancelled" || answered["call-2"] != "cancelled" {
		t.Fatalf("tool results = %v", answered)
	}
}

// stoppingTool is stopped by the person while it runs.
type stoppingTool struct{ cancel context.CancelFunc }

func (stoppingTool) Name() string { return "stopping" }
func (stoppingTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "stopping", Parameters: json.RawMessage(`{}`)}
}
func (s stoppingTool) Execute(context.Context, json.RawMessage, *tools.Environment) (tools.Result, error) {
	s.cancel()
	return tools.Result{}, nil
}

func TestAStoppedCallSaysWhetherItRan(t *testing.T) {
	call := func(id string) model.Content {
		return model.ToolCallContent(model.ToolCall{ID: id, Name: "stopping", Arguments: json.RawMessage(`{}`)})
	}
	client := &scriptedClient{responses: []model.Response{{
		Model: testModel, StopReason: model.StopToolUse,
		Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{call("call-1"), call("call-2")}},
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent, _, _ := newTestAgentWith(t, client, nil, tools.NewRegistry(stoppingTool{cancel}), nil)
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if stop, err := agent.RunTurn(ctx, session, say("go")); err != nil || stop != model.StopCancelled {
		t.Fatalf("stop = %q, err = %v", stop, err)
	}
	if len(session.Messages) != 4 {
		t.Fatalf("messages = %s", allText(session.Messages))
	}
	if got := session.Messages[2].Content[0].ToolResult.Text; !strings.Contains(got, "may have taken effect") {
		t.Errorf("the call that ran = %q", got)
	}
	if got := session.Messages[3].Content[0].ToolResult.Text; !strings.Contains(got, "before this call ran") {
		t.Errorf("the call that did not run = %q", got)
	}
}

func TestARefusalSaysWhoRefused(t *testing.T) {
	for _, c := range []struct {
		result approval.Result
		want   string
	}{
		{approval.Result{Decision: approval.DecisionRejectOnce, DecidedBy: "user"}, "Rejected by the user"},
		{approval.Result{Decision: approval.DecisionRejectOnce, DecidedBy: "judge", Reason: "too risky"}, "without an answer from the user, so the call was not run: too risky."},
		{approval.Result{Decision: approval.DecisionCancelled, DecidedBy: "user"}, "without an answer from the user, so the call was not run: no approval was given."},
	} {
		if got := refusal(c.result); !strings.Contains(got, c.want) {
			t.Errorf("%+v is told as %q", c.result, got)
		}
	}
}

func TestASupplementReachesTheModelButIsNotRecordedAsSaid(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{textResponse(testModel, "done")}}
	sink := &recordingSink{}
	agent, _, _ := newTestAgent(t, client, sink)
	agent.options.Supplements = func(*Session) []string { return []string{"from memory"} }
	agent.options.Steer = func(*Session) []model.Message { return []model.Message{say("a correction")} }
	session := NewSession("session-1", "node-1", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	if got := allText(client.requests[0].Messages); !strings.Contains(got, "from memory") || !strings.Contains(got, "a correction") {
		t.Fatalf("request = %s", got)
	}
	said := []string{}
	for _, event := range sink.events {
		if event.Kind == EventUserMessage {
			said = append(said, event.Text)
		}
	}
	if strings.Join(said, "|") != "go|a correction" {
		t.Fatalf("recorded as said by the user: %q", said)
	}
}

func TestAMessageSentDuringTheFinalAnswerIsStillAnswered(t *testing.T) {
	reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"}
	client := &scriptedClient{responses: []model.Response{textResponse(reference, "first"), textResponse(reference, "second")}}
	agent, _, _ := newTestAgent(t, client, &recordingSink{})
	waiting := []string{}
	agent.options.Steer = func(*Session) []model.Message {
		messages := []model.Message{}
		for _, text := range waiting {
			messages = append(messages, model.Message{Content: []model.Content{model.TextContent(text)}})
		}
		waiting = nil
		return messages
	}
	asked := 0
	agent.options.SteerPending = func() bool {
		if asked++; asked == 1 {
			waiting = []string{"wait"}
		}
		return len(waiting) > 0
	}
	session := NewSession("session-1", "node-1", t.TempDir(), nil, reference)
	if _, err := agent.RunTurn(context.Background(), session, model.Message{Content: []model.Content{model.TextContent("go")}}); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 2 {
		t.Fatalf("model calls = %d, want 2", len(client.requests))
	}
}
