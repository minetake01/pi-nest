package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// workKeeper allows everything and keeps what it was told of the work.
type workKeeper struct{ works []*approval.Work }

func (k *workKeeper) Authorize(_ context.Context, request approval.Request) (approval.Result, error) {
	k.works = append(k.works, request.Work)
	return approval.Result{Decision: approval.DecisionAllowOnce, DecidedBy: "gate"}, nil
}

func TestARequestComesWithTheWorkBeforeIt(t *testing.T) {
	call := func(id, command string) model.ToolCall {
		arguments, _ := json.Marshal(map[string]string{"command": command})
		return model.ToolCall{ID: id, Name: "guarded", Arguments: arguments}
	}
	client := &scriptedCalls{outcomes: []callOutcome{
		callsResponse(call("call-1", "copy")), callsResponse(call("call-2", "look"), call("call-3", "remove")), says("done", model.StopEndTurn),
	}}
	keeper, ran := &workKeeper{}, []string{}
	agent, sessions, _ := newTestAgentWith(t, client, &recordingSink{}, tools.NewRegistry(guardedTool{&ran}), keeper)
	if _, err := agent.RunTurn(context.Background(), newTestSession(t, sessions), userTurn("tidy up")); err != nil {
		t.Fatal(err)
	}
	if len(keeper.works) != 3 {
		t.Fatalf("%d requests", len(keeper.works))
	}
	if first := keeper.works[0]; first.Asked != "tidy up" || len(first.Steps) != 0 || len(first.Pending) != 0 {
		t.Errorf("first = %+v", first)
	}
	last := keeper.works[2]
	if len(last.Steps) != 1 || last.Steps[0] != (approval.Step{Tool: "guarded", Input: "copy", Result: "ok"}) {
		t.Errorf("steps = %+v", last.Steps)
	}
	if len(last.Pending) != 1 || last.Pending[0].Input != "look" {
		t.Errorf("pending = %+v", last.Pending)
	}
}

func TestTheWorkHoldsOnlyWhatThePersonSaidAndWhatCameToAnEnd(t *testing.T) {
	write := model.ToolCall{ID: "w", Name: "write", Arguments: []byte(`{"path":"a.txt","content":"secret"}`)}
	work := workOf([]model.Message{
		userTurn("make it"),
		{Role: model.RoleAssistant, Content: []model.Content{model.ToolCallContent(write), model.ToolCallContent(model.ToolCall{ID: "open", Name: "read"})}},
		{Role: model.RoleTool, Content: []model.Content{model.ToolResultContent(model.ToolResult{ToolCallID: "w", Text: "no", IsError: true})}},
		{Role: model.RoleUser, Origin: model.OriginMemory, Content: []model.Content{model.TextContent("a note")}},
	})
	if work.Asked != "make it" || len(work.Steps) != 1 || !work.Steps[0].Failed ||
		!strings.Contains(work.Steps[0].Input, "a.txt") || strings.Contains(work.Steps[0].Input, "secret") {
		t.Fatalf("work = %+v", work)
	}
}
