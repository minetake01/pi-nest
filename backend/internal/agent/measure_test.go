package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// pacedClient waits before its first token and again before it ends.
type pacedClient struct {
	*scriptedClient
	wait time.Duration
}

func (c pacedClient) Stream(ctx context.Context, request model.Request) (<-chan model.StreamEvent, error) {
	time.Sleep(c.wait)
	source, err := c.scriptedClient.Stream(ctx, request)
	if err != nil {
		return nil, err
	}
	paced := make(chan model.StreamEvent)
	go func() {
		defer close(paced)
		for event := range source {
			if event.Type == model.EventDone {
				time.Sleep(c.wait)
			}
			paced <- event
		}
	}()
	return paced, nil
}

type sleepingTool struct{ wait time.Duration }

func (sleepingTool) Name() string { return "nap" }
func (sleepingTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "nap", Parameters: json.RawMessage(`{"type":"object"}`)}
}
func (s sleepingTool) Execute(context.Context, json.RawMessage, *tools.Environment) (tools.Result, error) {
	time.Sleep(s.wait)
	return tools.Result{Text: "rested"}, nil
}

func TestATurnRecordsHowLongItsCallsAndToolsTook(t *testing.T) {
	const wait = 40 * time.Millisecond
	calling := model.Response{Model: testModel, StopReason: model.StopToolUse, Usage: model.Usage{InputTokens: 1_000_000}, Message: model.Message{
		Role: model.RoleAssistant, Content: []model.Content{model.ToolCallContent(model.ToolCall{ID: "c", Name: "nap", Arguments: json.RawMessage(`{}`)})},
	}}
	answer := textResponse(testModel, "done")
	answer.Account = "account-1"
	client := &scriptedClient{responses: []model.Response{calling, answer, textResponse(testModel, "again")}}
	sink := &recordingSink{}
	agent, _, _ := newTestAgentWith(t, pacedClient{client, wait}, sink, tools.NewRegistry(sleepingTool{wait}), nil)
	agent.options.Price = func(model.Reference) *model.Price { return &model.Price{Rates: model.Rates{Input: 2}} }
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	for range 2 {
		if _, err := agent.RunTurn(context.Background(), session, model.Message{Content: []model.Content{model.TextContent("go")}}); err != nil {
			t.Fatal(err)
		}
	}
	calls, turns := []Event{}, []int{}
	for _, event := range sink.events {
		switch event.Kind {
		case EventTurnUsage:
			calls = append(calls, event)
			turns = append(turns, event.Turn)
			if first := event.Call.FirstToken; first == nil || *first < wait || event.Call.Duration < *first+wait {
				t.Errorf("call = %+v", event.Call)
			}
		case EventToolResult:
			if event.Ran == nil || event.Ran.Duration < wait || event.Ran.StartedAt.IsZero() {
				t.Errorf("tool ran %+v", event.Ran)
			}
		}
	}
	if len(turns) != 3 || turns[0] != 1 || turns[1] != 1 || turns[2] != 2 {
		t.Fatalf("turns = %v", turns)
	}
	if cost := calls[0].Call.CostUSD; cost == nil || *cost != 2 {
		t.Errorf("cost = %v", cost)
	}
	if calls[1].Call.Account != "account-1" {
		t.Errorf("account = %q", calls[1].Call.Account)
	}
}
