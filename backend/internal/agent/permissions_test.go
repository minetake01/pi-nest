package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/shell"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// guardedTool needs an approval, and notes what ran.
type guardedTool struct{ ran *[]string }

func (guardedTool) Name() string { return "guarded" }

func (guardedTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "guarded", Parameters: json.RawMessage(`{"type":"object"}`)}
}

func (guardedTool) ApprovalRequest(call model.ToolCall) (approval.Request, bool) {
	return approval.Request{ToolName: "guarded", Command: call.ID}, true
}

func (g guardedTool) Execute(_ context.Context, _ json.RawMessage, env *tools.Environment) (tools.Result, error) {
	*g.ran = append(*g.ran, env.CallID)
	return tools.Result{Text: "ok"}, nil
}

// meetingJudge answers only when all requests are before it.
type meetingJudge struct {
	arrived chan struct{}
	all     int
	asked   []string
}

func (j *meetingJudge) JudgeEarly(ctx context.Context, request approval.Request) *approval.Verdict {
	j.arrived <- struct{}{}
	for len(j.arrived) < j.all {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Millisecond):
		}
	}
	return &approval.Verdict{Safe: request.RequestID != "call-2", Reason: "judged " + request.RequestID}
}

func (j *meetingJudge) Authorize(_ context.Context, request approval.Request) (approval.Result, error) {
	j.asked = append(j.asked, request.RequestID)
	if request.Verdict == nil || request.Verdict.Reason != "judged "+request.RequestID {
		return approval.Result{Decision: approval.DecisionCancelled, Reason: "the verdict of another call"}, nil
	}
	if !request.Verdict.Safe {
		return approval.Result{Decision: approval.DecisionRejectOnce, DecidedBy: "user"}, nil
	}
	return approval.Result{Decision: approval.DecisionAllowOnce, DecidedBy: "gate"}, nil
}

func TestCallsAreJudgedSideBySideAndSettledInOrder(t *testing.T) {
	ids := []string{"call-1", "call-2", "call-3"}
	calls := []model.ToolCall{}
	for _, id := range ids {
		calls = append(calls, model.ToolCall{ID: id, Name: "guarded", Arguments: []byte(`{}`)})
	}
	client := &scriptedCalls{outcomes: []callOutcome{callsResponse(calls...), says("done", model.StopEndTurn)}}
	judge := &meetingJudge{arrived: make(chan struct{}, len(ids)), all: len(ids)}
	ran, sink := []string{}, &recordingSink{}
	agent, sessions, _ := newTestAgentWith(t, client, sink, tools.NewRegistry(guardedTool{&ran}), judge)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := agent.RunTurn(ctx, newTestSession(t, sessions), userTurn("hi")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(judge.asked, ids) || !slices.Equal(ran, []string{"call-1", "call-3"}) {
		t.Fatalf("asked %v, ran %v", judge.asked, ran)
	}
	recorded := []string{}
	for _, event := range sinkEvents(sink) {
		if event.Kind == EventPermission {
			recorded = append(recorded, event.RequestID)
		}
	}
	if !slices.Equal(recorded, ids) {
		t.Fatalf("recorded %v", recorded)
	}
}

func TestARefusedCommandNeverReachesTheShellThatWaitedForIt(t *testing.T) {
	name := shell.For(domain.HostOS(runtime.GOOS))
	if _, err := exec.LookPath(name); err != nil {
		t.Skip(err)
	}
	shell, _ := tools.NewShellTool(name)
	call := func(id, command string) model.ToolCall {
		arguments, _ := json.Marshal(map[string]string{"command": command})
		return model.ToolCall{ID: id, Name: name, Arguments: arguments}
	}
	client := &scriptedClient{responses: []model.Response{
		*callsResponse(call("call-1", "echo a > one"), call("call-2", "echo b > two"), call("call-3", "echo c > three")).response,
		textResponse(testModel, "done"),
	}}
	judge := &meetingJudge{arrived: make(chan struct{}, 3), all: 3}
	agent, _, _ := newTestAgentWith(t, client, nil, tools.NewRegistry(shell), judge)
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	if _, err := agent.RunTurn(context.Background(), session, say("go")); err != nil {
		t.Fatal(err)
	}
	written, _ := os.ReadDir(session.Cwd)
	names := []string{}
	for _, file := range written {
		names = append(names, filepath.Base(file.Name()))
	}
	if !slices.Equal(names, []string{"one", "three"}) {
		t.Fatalf("written: %v", names)
	}
}
