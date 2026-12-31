package approval

import (
	"context"
	"errors"
	"testing"
)

type fakeJudge struct {
	safe   bool
	reason string
	err    error
	calls  int
}

func (j *fakeJudge) Judge(context.Context, Request) (bool, string, error) {
	j.calls++
	return j.safe, j.reason, j.err
}

type fakeHuman struct {
	decision Decision
	err      error
	calls    int
}

func (h *fakeHuman) RequestApproval(context.Context, Request) (Result, error) {
	h.calls++
	return Result{Decision: h.decision, DecidedBy: "user"}, h.err
}

func TestAutoSafeAllowsJudgeApprovedCommandWithoutHuman(t *testing.T) {
	judge := &fakeJudge{safe: true, reason: "read-only"}
	human := &fakeHuman{decision: DecisionRejectOnce}
	gate, _ := NewGate(ModeAutoSafe, judge, human)
	result, err := gate.Authorize(context.Background(), Request{ToolName: "bash", Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionAllowOnce || result.DecidedBy != "gate" || judge.calls != 1 || human.calls != 0 {
		t.Fatalf("result = %+v, judge=%d human=%d", result, judge.calls, human.calls)
	}
}

func TestAutoSafeAsksHumanWhenUnsafeOrJudgeFails(t *testing.T) {
	for _, test := range []struct {
		name  string
		judge *fakeJudge
	}{
		{name: "unsafe", judge: &fakeJudge{safe: false}},
		{name: "judge error", judge: &fakeJudge{err: errors.New("unavailable")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			human := &fakeHuman{decision: DecisionAllowOnce}
			gate, _ := NewGate(ModeAutoSafe, test.judge, human)
			result, err := gate.Authorize(context.Background(), Request{ToolName: "bash", Command: "rm -rf build"})
			if err != nil {
				t.Fatal(err)
			}
			if result.Decision != DecisionAllowOnce || result.DecidedBy != "user" || human.calls != 1 {
				t.Fatalf("result = %+v human=%d", result, human.calls)
			}
		})
	}
}

func TestSupervisedAlwaysAsksHuman(t *testing.T) {
	judge := &fakeJudge{safe: true}
	human := &fakeHuman{decision: DecisionRejectOnce}
	gate, _ := NewGate(ModeSupervised, judge, human)
	result, err := gate.Authorize(context.Background(), Request{ToolName: "bash", Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionRejectOnce || result.DecidedBy != "user" || judge.calls != 0 || human.calls != 1 {
		t.Fatalf("result = %+v judge=%d human=%d", result, judge.calls, human.calls)
	}
}

func TestAllowAllBypassesJudgeAndHuman(t *testing.T) {
	judge := &fakeJudge{safe: false}
	human := &fakeHuman{decision: DecisionRejectOnce}
	gate, _ := NewGate(ModeAllowAll, judge, human)
	result, err := gate.Authorize(context.Background(), Request{ToolName: "bash", Command: "rm -rf build"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionAllowOnce || judge.calls != 0 || human.calls != 0 {
		t.Fatalf("result = %+v judge=%d human=%d", result, judge.calls, human.calls)
	}
}

func TestGateFailsClosedWithoutHuman(t *testing.T) {
	gate, _ := NewGate(ModeSupervised, nil, nil)
	result, err := gate.Authorize(context.Background(), Request{ToolName: "bash", Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != DecisionCancelled {
		t.Fatalf("result = %+v", result)
	}
}

func TestAnEarlyVerdictCountsOnlyWhereTheJudgeDecides(t *testing.T) {
	for _, test := range []struct {
		mode    Mode
		verdict Verdict
		human   int
	}{
		{ModeAutoSafe, Verdict{Safe: true}, 0},
		{ModeAutoSafe, Verdict{}, 1},
		{ModeAutoSafe, Verdict{Safe: true, Err: errors.New("unavailable")}, 1},
		{ModeSupervised, Verdict{Safe: true}, 1},
	} {
		judge, human := &fakeJudge{safe: true}, &fakeHuman{decision: DecisionRejectOnce}
		gate, _ := NewGate(test.mode, judge, human)
		result, err := gate.Authorize(context.Background(), Request{Command: "x", Verdict: &test.verdict})
		if err != nil || judge.calls != 0 || human.calls != test.human || (result.Decision == DecisionAllowOnce) != (test.human == 0) {
			t.Errorf("%+v: result = %+v, %v, judge=%d human=%d", test, result, err, judge.calls, human.calls)
		}
	}
}
