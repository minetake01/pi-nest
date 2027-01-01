package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

// callOutcome is what one model call does: it either fails or answers.
type callOutcome struct {
	err      error
	response *model.Response
}

func fails(err error) callOutcome { return callOutcome{err: err} }

func says(text string, stop model.StopReason) callOutcome {
	return callOutcome{response: &model.Response{
		Model:      model.Reference{Backend: model.BackendDirect, Provider: "test", Model: "m"},
		Message:    model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent(text)}},
		StopReason: stop,
	}}
}

// callsTool answers with one tool call for the loop to run.
func callsTool(name, arguments string) callOutcome {
	return callOutcome{response: &model.Response{
		Model: model.Reference{Backend: model.BackendDirect, Provider: "test", Model: "m"},
		Message: model.Message{Role: model.RoleAssistant, Content: []model.Content{
			model.ToolCallContent(model.ToolCall{ID: "call-1", Name: name, Arguments: []byte(arguments)}),
		}},
		StopReason: model.StopToolUse,
	}}
}

// scriptedCalls answers one scripted outcome per call, in order.
type scriptedCalls struct {
	mu       sync.Mutex
	outcomes []callOutcome
	requests []model.Request
}

func (c *scriptedCalls) Stream(_ context.Context, request model.Request) (<-chan model.StreamEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, request)
	events := make(chan model.StreamEvent, 2)
	if len(c.outcomes) == 0 {
		close(events)
		return events, nil
	}
	outcome := c.outcomes[0]
	c.outcomes = c.outcomes[1:]
	if outcome.err != nil {
		events <- model.StreamEvent{Type: model.EventError, Err: outcome.err}
		close(events)
		return events, nil
	}
	events <- model.StreamEvent{Type: model.EventDone, Response: outcome.response}
	close(events)
	return events, nil
}

func fastRetry() *model.RetryPolicy {
	return &model.RetryPolicy{MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond}
}

func sinkEvents(sink *recordingSink) []Event {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return append([]Event{}, sink.events...)
}

func newTestSession(t *testing.T, sessions *SessionStore) *Session {
	t.Helper()
	session := NewSession("s-"+strings.ReplaceAll(t.Name(), "/", "-"), "node", t.TempDir(), nil, model.Reference{Backend: model.BackendDirect, Provider: "test", Model: "m"})
	if err := sessions.Save(session); err != nil {
		t.Fatal(err)
	}
	return session
}

func userTurn(text string) model.Message {
	return model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}}
}

func TestCallRetriesTemporaryFailures(t *testing.T) {
	client := &scriptedCalls{outcomes: []callOutcome{
		fails(errors.New("the provider is overloaded")),
		fails(errors.New("connection reset by peer")),
		says("done", model.StopEndTurn),
	}}
	sink := &recordingSink{}
	agent, sessions, _ := newTestAgent(t, client, sink)
	agent.options.Retry = fastRetry()
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if len(client.requests) != 3 {
		t.Fatalf("the call ran %d times, want 3", len(client.requests))
	}
	retries := 0
	for _, event := range sinkEvents(sink) {
		if event.Kind == EventRetry {
			retries++
		}
	}
	if retries != 2 {
		t.Fatalf("the record shows %d retries, want 2", retries)
	}
}

func TestCallKeepsQuotaAndRequestFailures(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"quota", errors.New("insufficient_quota")},
		{"request", errors.New("the request is malformed")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := &scriptedCalls{outcomes: []callOutcome{fails(test.err)}}
			sink := &recordingSink{}
			agent, sessions, _ := newTestAgent(t, client, sink)
			agent.options.Retry = fastRetry()
			session := newTestSession(t, sessions)
			if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err == nil {
				t.Fatalf("RunTurn succeeded on %v", test.err)
			}
			if len(client.requests) != 1 {
				t.Fatalf("the call ran %d times, want one without a retry", len(client.requests))
			}
		})
	}
}

func TestRunTurnRecoversFromContextOverflow(t *testing.T) {
	client := &scriptedCalls{outcomes: []callOutcome{
		says("an earlier answer", model.StopEndTurn),
		fails(errors.New("your prompt is too long for this model")),
		says("the conversation so far", model.StopEndTurn),
		says("done", model.StopEndTurn),
	}}
	sink := &recordingSink{}
	agent, sessions, _ := newTestAgent(t, client, sink)
	agent.options.Retry = fastRetry()
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("begin work")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if len(client.requests) != 4 {
		t.Fatalf("the model was called %d times, want 4 (first turn, failed, summary, retry)", len(client.requests))
	}
	recoveries := 0
	for _, event := range sinkEvents(sink) {
		if event.Kind == EventRetry && event.Attempt == 1 {
			recoveries++
		}
	}
	if recoveries != 1 {
		t.Fatalf("the record shows %d recoveries, want 1", recoveries)
	}
}

func TestRunTurnRecoversASecondTimeAfterToolWork(t *testing.T) {
	dir := t.TempDir()
	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &scriptedCalls{outcomes: []callOutcome{
		says("an earlier answer", model.StopEndTurn),
		fails(errors.New("your prompt is too long")),
		says("summary one", model.StopEndTurn),
		callsTool("read", `{"path":`+strconv.Quote(note)+`}`),
		fails(errors.New("your prompt is too long")),
		says("summary two", model.StopEndTurn),
		says("done", model.StopEndTurn),
	}}
	agent, sessions, _ := newTestAgent(t, client, &recordingSink{})
	agent.options.Retry = fastRetry()
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("begin work")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if len(client.requests) != 7 {
		t.Fatalf("the model was called %d times, want 7 (first turn, 2 failed calls, 2 summaries, tool call, retry)", len(client.requests))
	}
}

func TestATurnGivesUpAfterTwoRecoveries(t *testing.T) {
	full := fails(errors.New("your prompt is too long"))
	client := &scriptedCalls{outcomes: []callOutcome{
		says("an earlier answer", model.StopEndTurn),
		full, says("summary one", model.StopEndTurn), callsTool("read", `{}`),
		full, says("summary two", model.StopEndTurn), callsTool("read", `{}`),
		full, says("summary three", model.StopEndTurn), says("done", model.StopEndTurn),
	}}
	agent, sessions, _ := newTestAgent(t, client, &recordingSink{})
	agent.options.Retry = fastRetry()
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("begin work")); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); !model.IsOverflow(err) {
		t.Fatalf("err = %v, want the overflow", err)
	}
	if len(client.requests) != 8 {
		t.Fatalf("the model was called %d times, want 8", len(client.requests))
	}
}

func TestRunTurnRefusesCallsOfALengthStoppedResponse(t *testing.T) {
	cut := says("", model.StopMaxTokens)
	cut.response.Message.Content = append(cut.response.Message.Content, model.Content{
		Type:     model.ContentToolCall,
		ToolCall: &model.ToolCall{ID: "call-1", Name: "write", Arguments: []byte(`{"path":"x.txt"}`)},
	})
	client := &scriptedCalls{outcomes: []callOutcome{
		cut,
		says("done", model.StopEndTurn),
	}}
	sink := &recordingSink{}
	agent, sessions, _ := newTestAgent(t, client, sink)
	agent.options.Retry = fastRetry()
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	for _, event := range sinkEvents(sink) {
		if event.Kind == EventToolResult && event.ToolStatus != "failed" {
			t.Fatalf("a truncated call's result reported status %s, want failed", event.ToolStatus)
		}
	}
	for _, message := range session.Messages {
		for _, part := range message.Content {
			if part.ToolResult != nil && !part.ToolResult.IsError {
				t.Fatal("a truncated call was answered without an error")
			}
		}
	}
}

func TestAnAnswerCutForTheContextIsAskedForAgain(t *testing.T) {
	earlier := []model.Message{userTurn("begin"), {Role: model.RoleAssistant, Content: []model.Content{model.TextContent("done")}}}
	for name, c := range map[string]struct {
		messages        []model.Message
		measured, limit int
		prompt          string
		again           bool
	}{
		"the limit was lowered":        {earlier, 7000, 4000, "on", true},
		"the answer reached the limit": {earlier, 7000, 2000, "on", false},
		"the context is half empty":    {earlier, 4000, 8000, "on", false},
		"nothing to summarize":         {nil, 0, 4000, strings.Repeat("x", 4*7000), false},
	} {
		client := &scriptedCalls{outcomes: []callOutcome{
			says("half an ans", model.StopMaxTokens), says("summary", model.StopEndTurn), says("a whole answer", model.StopEndTurn),
		}}
		sink := &recordingSink{}
		agent, sessions, _ := newTestAgent(t, client, sink)
		agent.options.Limits = func(model.Reference) *model.Capabilities {
			return &model.Capabilities{ContextWindow: 10_000, MaxOutputTokens: c.limit}
		}
		session := newTestSession(t, sessions)
		session.Messages = append(session.Messages, c.messages...)
		session.MeasuredTokens, session.MeasuredMessages = c.measured, len(c.messages)
		stop, err := agent.RunTurn(context.Background(), session, userTurn(c.prompt))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		said, calls := "half an ans", 1
		if c.again {
			said, calls = "a whole answer", 3
		}
		if len(client.requests) != calls || (stop == model.StopMaxTokens) == c.again {
			t.Errorf("%s: %d model calls, want %d; stop = %s", name, len(client.requests), calls, stop)
			continue
		}
		if got := joinText(session.Messages[len(session.Messages)-1].Content); got != said {
			t.Errorf("%s: answered %q", name, got)
		}
		if last := client.requests[calls-1].MaxOutputTokens; c.again && last != c.limit {
			t.Errorf("%s: %d tokens offered after the summary, want %d", name, last, c.limit)
		}
		usages := 0
		for _, event := range sinkEvents(sink) {
			if event.Kind == EventTurnUsage {
				usages++
			}
			if c.again && event.Text == "half an ans" {
				t.Errorf("%s: the dropped answer was recorded", name)
			}
		}
		if usages != calls {
			t.Errorf("%s: %d of %d calls were counted", name, usages, calls)
		}
	}
}

func TestAFullWindowIsToldFromALongAnswer(t *testing.T) {
	window := func(tokens int) *model.Capabilities { return &model.Capabilities{ContextWindow: tokens} }
	for name, c := range map[string]struct {
		limits          *model.Capabilities
		input, measured int
		want            bool
	}{
		"unknown limits":             {nil, 5000, 5000, false},
		"unknown window":             {window(0), 5000, 5000, false},
		"the input fills it":         {window(1000), 990, 0, true},
		"the input leaves room":      {window(1000), 989, 0, false},
		"the context fills it":       {window(1000), 0, 1000, true},
		"the context leaves a token": {window(1000), 0, 999, false},
	} {
		response := &model.Response{Usage: model.Usage{InputTokens: c.input}}
		if got := stoppedByContext(&Session{MeasuredTokens: c.measured}, model.Request{}, response, c.limits); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRunTurnRecoversWhenAStopRunsOutOfContext(t *testing.T) {
	limits := &model.Capabilities{ContextWindow: 100}
	full := says("", model.StopMaxTokens)
	full.response.Usage = model.Usage{InputTokens: 100}
	full.response.Message.Content = append(full.response.Message.Content, model.Content{
		Type:     model.ContentToolCall,
		ToolCall: &model.ToolCall{ID: "call-1", Name: "read", Arguments: []byte(`{"path":"x.txt"}`)},
	})
	client := &scriptedCalls{outcomes: []callOutcome{
		says("an earlier answer", model.StopEndTurn),
		full,
		says("summary", model.StopEndTurn),
		says("done", model.StopEndTurn),
	}}
	agent, sessions, _ := newTestAgent(t, client, &recordingSink{})
	agent.options.Retry = fastRetry()
	agent.options.Limits = func(model.Reference) *model.Capabilities { return limits }
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("begin work")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if len(client.requests) != 4 {
		t.Fatalf("the model was called %d times, want 4 (first turn, stopped, summary, retry)", len(client.requests))
	}
}
