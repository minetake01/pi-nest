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

	"github.com/minetake01/pi-nest/node-go/internal/approval"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/snapshot"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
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
	sessions, err := OpenSessionStore(filepath.Join(dir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	snapshots, err := snapshot.Open(filepath.Join(dir, "snapshots"))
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

func TestAgentRunsTextTurnAndSnapshotsContext(t *testing.T) {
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
	agent, sessions, snapshots := newTestAgent(t, client, sink)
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
	if session.Status != "idle" || session.Turn != 1 || len(session.Messages) != 2 {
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
	records, err := sessions.ReadSnapshots("session-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Kind != "request" || records[1].Kind != "response" {
		t.Fatalf("snapshot records = %+v", records)
	}
	for _, record := range records {
		if _, err := snapshots.Get(record.Digest); err != nil {
			t.Fatalf("snapshot %s: %v", record.Digest, err)
		}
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
	shellName := tools.ShellNameForOS(runtime.GOOS)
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
