package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/spill"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// blockingTool signals each start and waits for its release before it
// answers. A tool that does not promise concurrency runs alone, so it only
// has to signal and answer.
type blockingTool struct {
	name    string
	promise bool
	started chan struct{}
	release chan struct{}
}

func (t *blockingTool) Name() string { return t.name }

func (t *blockingTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (t *blockingTool) ConcurrencySafe(json.RawMessage) bool { return t.promise }

func (t *blockingTool) Execute(_ context.Context, _ json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	t.started <- struct{}{}
	<-t.release
	return tools.Result{Text: "ok"}, nil
}

// delayedTool answers after the milliseconds its arguments name.
type delayedTool struct{}

func (delayedTool) Name() string { return "delayed" }

func (delayedTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "delayed", Parameters: json.RawMessage(`{"type":"object","properties":{"ms":{"type":"number"}}}`)}
}

func (delayedTool) ConcurrencySafe(json.RawMessage) bool { return true }

func (delayedTool) Execute(_ context.Context, raw json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	var args struct {
		Ms int `json:"ms"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return tools.Result{Text: err.Error(), IsError: true}, nil
	}
	time.Sleep(time.Duration(args.Ms) * time.Millisecond)
	return tools.Result{Text: fmt.Sprintf("ms=%d", args.Ms)}, nil
}

func callsResponse(calls ...model.ToolCall) callOutcome {
	content := make([]model.Content, 0, len(calls))
	for _, call := range calls {
		content = append(content, model.ToolCallContent(call))
	}
	return callOutcome{response: &model.Response{
		Model:      model.Reference{Backend: model.BackendDirect, Provider: "test", Model: "m"},
		Message:    model.Message{Role: model.RoleAssistant, Content: content},
		StopReason: model.StopToolUse,
	}}
}

// verboseTool answers with more text than the answer keeps inline.
type verboseTool struct{}

func (verboseTool) Name() string { return "verbose" }

func (verboseTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "verbose", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (verboseTool) Execute(_ context.Context, _ json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	return tools.Result{Text: strings.Repeat("word ", 40*1024)}, nil
}

func waitSignal(t *testing.T, signal chan struct{}, message string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal(message)
	}
}

func TestPromisedCallsRunSideBySide(t *testing.T) {
	block := &blockingTool{name: "block", promise: true, started: make(chan struct{}, 4), release: make(chan struct{})}
	client := &scriptedCalls{outcomes: []callOutcome{
		callsResponse(
			model.ToolCall{ID: "call-1", Name: "block", Arguments: []byte(`{}`)},
			model.ToolCall{ID: "call-2", Name: "block", Arguments: []byte(`{}`)},
		),
		says("done", model.StopEndTurn),
	}}
	agent, sessions, _ := newTestAgentWith(t, client, &recordingSink{}, tools.NewRegistry(block), nil)
	session := newTestSession(t, sessions)
	done := make(chan error, 1)
	go func() {
		_, err := agent.RunTurn(context.Background(), session, userTurn("hi"))
		done <- err
	}()
	waitSignal(t, block.started, "the first promised call did not start")
	waitSignal(t, block.started, "the second promised call did not start beside the first")
	close(block.release)
	if err := <-done; err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
}

func TestResultsAreAnsweredInTheModelOrder(t *testing.T) {
	client := &scriptedCalls{outcomes: []callOutcome{
		callsResponse(
			model.ToolCall{ID: "call-1", Name: "delayed", Arguments: []byte(`{"ms":150}`)},
			model.ToolCall{ID: "call-2", Name: "delayed", Arguments: []byte(`{"ms":10}`)},
		),
		says("done", model.StopEndTurn),
	}}
	sink := &recordingSink{}
	agent, sessions, _ := newTestAgentWith(t, client, sink, tools.NewRegistry(delayedTool{}), nil)
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	order := make([]string, 0)
	for _, event := range sinkEvents(sink) {
		if event.Kind == EventToolResult {
			order = append(order, event.ToolCallID)
		}
	}
	if len(order) != 2 || order[0] != "call-1" || order[1] != "call-2" {
		t.Fatalf("the results were answered in the order %v, want the model's order", order)
	}
}

func TestUnpromisedCallRunsAlone(t *testing.T) {
	block := &blockingTool{name: "block", promise: true, started: make(chan struct{}, 4), release: make(chan struct{})}
	slow := &blockingTool{name: "slow", promise: false, started: make(chan struct{}, 4), release: make(chan struct{})}
	client := &scriptedCalls{outcomes: []callOutcome{
		callsResponse(
			model.ToolCall{ID: "call-1", Name: "block", Arguments: []byte(`{}`)},
			model.ToolCall{ID: "call-2", Name: "slow", Arguments: []byte(`{}`)},
		),
		says("done", model.StopEndTurn),
	}}
	agent, sessions, _ := newTestAgentWith(t, client, &recordingSink{}, tools.NewRegistry(block, slow), nil)
	session := newTestSession(t, sessions)
	done := make(chan error, 1)
	go func() {
		_, err := agent.RunTurn(context.Background(), session, userTurn("hi"))
		done <- err
	}()
	waitSignal(t, block.started, "the promised call did not start")
	select {
	case <-slow.started:
		t.Fatal("the unpromised call started beside the promised one")
	case <-time.After(100 * time.Millisecond):
	}
	close(block.release)
	waitSignal(t, slow.started, "the unpromised call did not run after the promised one")
	close(slow.release)
	if err := <-done; err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
}

func TestARefusedCallDoesNotHoldBackItsSiblings(t *testing.T) {
	registry := tools.NewRegistry(delayedTool{}, verboseTool{})
	calls := []model.ToolCall{}
	for _, name := range []string{"delayed", "delayed", "delayed", "verbose", "delayed", "delayed"} {
		calls = append(calls, model.ToolCall{Name: name, Arguments: []byte(`{}`)})
	}
	runs := planRuns(calls, []bool{false, true, true, true, true, false}, registry)
	if got := fmt.Sprint(runs); got != "[[0] [1 2] [3] [4] [5]]" {
		t.Fatalf("runs = %s", got)
	}
}

func TestASpilledResultIsCutBetweenCharacters(t *testing.T) {
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	agent := &Agent{options: Options{Spills: spills}}
	cut := func(result tools.Result) string {
		return agent.spillResult(model.ToolCall{Name: "verbose"}, &tools.Environment{SessionID: "s"}, result).Text
	}
	// Both cuts fall into a character of three bytes.
	text := "a" + strings.Repeat("日", 20_000) + "b"
	got := cut(tools.Result{Text: text})
	end := "a" + strings.Repeat("日", 4095)
	if !utf8.ValidString(got) || !strings.HasPrefix(got, end+"\n\n[... ") || !strings.HasSuffix(got, " ...]\n\n"+strings.Repeat("日", 4095)+"b") {
		t.Errorf("the preview is cut badly: %d bytes", len(got))
	}
	if omitted := fmt.Sprintf("[... %d bytes omitted", len(text)-2*len(end)); !strings.Contains(got, omitted) {
		t.Errorf("the preview does not say %q", omitted)
	}

	fits := strings.Repeat("x", maxInlineBytes)
	if cut(tools.Result{Text: fits}) != fits {
		t.Error("a result that fits was spilled")
	}
	if cut(tools.Result{Text: text, IsError: true}) != text {
		t.Error("an error was spilled")
	}
	agent.options.Spills = nil
	if cut(tools.Result{Text: text}) != text {
		t.Error("a result was cut without a place for the rest")
	}
}

func TestAnOversizedResultIsSpilled(t *testing.T) {
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	client := &scriptedCalls{outcomes: []callOutcome{
		callsResponse(model.ToolCall{ID: "call-1", Name: "verbose", Arguments: []byte(`{}`)}),
		says("done", model.StopEndTurn),
	}}
	agent, sessions, _ := newTestAgentWith(t, client, &recordingSink{}, tools.NewRegistry(verboseTool{}), nil)
	agent.options.Spills = spills
	session := newTestSession(t, sessions)
	if _, err := agent.RunTurn(context.Background(), session, userTurn("hi")); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	var answer string
	for _, message := range session.Messages {
		for _, part := range message.Content {
			if part.ToolResult != nil && part.ToolResult.ToolCallID == "call-1" {
				answer = part.ToolResult.Text
			}
		}
	}
	marker := "Full result: "
	at := strings.Index(answer, marker)
	if at < 0 {
		t.Fatalf("the spilled result keeps no locator: %d bytes", len(answer))
	}
	if len(answer) > 40*1024 {
		t.Fatalf("the spilled result stays in the answer at %d bytes", len(answer))
	}
	locator := answer[at+len(marker):]
	if end := strings.Index(locator, "."); end >= 0 {
		locator = locator[:end]
	}
	spilled, err := os.ReadFile(strings.TrimSpace(locator))
	if err != nil {
		t.Fatalf("read the spill file: %v", err)
	}
	if len(spilled) != len(strings.Repeat("word ", 40*1024)) {
		t.Fatalf("the spill file keeps %d bytes, want the whole result", len(spilled))
	}
}

func TestToolsThatCutTheirOwnResultAreNotCutAgain(t *testing.T) {
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "ja.txt"), []byte(strings.Repeat("日本語の長い行です。\n", 1900)), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := &Agent{options: Options{Spills: spills, Tools: tools.NewRegistry(tools.ReadTool{})}}
	answer := agent.executeCall(context.Background(), model.ToolCall{ID: "c", Name: "read", Arguments: []byte(`{"path":"ja.txt"}`)}, &tools.Environment{Cwd: folder, SessionID: "s"})
	if answer.IsError || len(answer.Text) < tools.MaxResultBytes-100 || strings.Contains(answer.Text, "omitted") || !strings.Contains(answer.Text, "to continue.]") {
		t.Fatalf("%d bytes: %q", len(answer.Text), answer.Text[max(0, len(answer.Text)-300):])
	}
}
