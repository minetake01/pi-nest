package approval

import (
	"context"
	"fmt"
)

type Mode string

const (
	ModeSupervised Mode = "supervised"
	ModeAutoSafe   Mode = "auto_safe"
	ModeAllowAll   Mode = "allow_all"
)

type Decision string

const (
	DecisionAllowOnce  Decision = "allow_once"
	DecisionRejectOnce Decision = "reject_once"
	DecisionCancelled  Decision = "cancelled"
)

type Option struct {
	OptionID string `json:"option_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type Request struct {
	RequestID   string
	SessionID   string
	ToolName    string
	Title       string
	Description string
	Command     string
	// Cwd is where the call would run. What a relative path in the command
	// means depends on it.
	Cwd     string
	Options []Option
	// Verdict is what the judge said ahead of the request; nil lets it be asked.
	Verdict *Verdict
}

// Verdict is the answer of a judge. With an Err there is none.
type Verdict struct {
	Safe   bool
	Reason string
	Err    error
	// By names the judge.
	By string
}

type Result struct {
	Decision  Decision
	DecidedBy string
	Reason    string
}

// AllowedAll is the answer to every request while the mode is allow_all.
var AllowedAll = Result{Decision: DecisionAllowOnce, DecidedBy: "gate", Reason: "approval mode allow_all"}

// HumanApprover waits for a person. The result says who decided, because the
// mode can change to allow_all while the question is open.
type HumanApprover interface {
	RequestApproval(ctx context.Context, request Request) (Result, error)
}

type Judge interface {
	Judge(ctx context.Context, request Request) (safe bool, reason string, err error)
}

type Authorizer interface {
	Authorize(ctx context.Context, request Request) (Result, error)
}

// EarlyJudge is an Authorizer whose judge can look at requests before it is their
// turn, several at a time. The verdict decides nothing by itself: it goes along
// with the request, and is nil when the judge has no say now.
type EarlyJudge interface {
	JudgeEarly(ctx context.Context, request Request) *Verdict
}

type Gate struct {
	mode  Mode
	judge Judge
	human HumanApprover
}

func NewGate(mode Mode, judge Judge, human HumanApprover) (*Gate, error) {
	switch mode {
	case ModeSupervised, ModeAutoSafe, ModeAllowAll:
	default:
		return nil, fmt.Errorf("unknown approval mode %q", mode)
	}
	return &Gate{mode: mode, judge: judge, human: human}, nil
}

func (g *Gate) Authorize(ctx context.Context, request Request) (Result, error) {
	if g == nil {
		return Result{Decision: DecisionCancelled, DecidedBy: "gate", Reason: "approval gate is not configured"}, nil
	}
	if len(request.Options) == 0 {
		request.Options = []Option{
			{OptionID: "allow_once", Name: "Allow", Kind: "allow_once"},
			{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
		}
	}
	switch g.mode {
	case ModeAllowAll:
		return AllowedAll, nil
	case ModeSupervised:
		return g.askHuman(ctx, request)
	case ModeAutoSafe:
		if g.judge == nil {
			return g.askHuman(ctx, request)
		}
		verdict := request.Verdict
		if verdict == nil {
			verdict = &Verdict{}
			verdict.Safe, verdict.Reason, verdict.Err = g.judge.Judge(ctx, request)
		}
		if verdict.Err == nil && verdict.Safe {
			return Result{Decision: DecisionAllowOnce, DecidedBy: "gate", Reason: verdict.Reason}, nil
		}
		return g.askHuman(ctx, request)
	default:
		return Result{}, fmt.Errorf("unknown approval mode %q", g.mode)
	}
}

func (g *Gate) askHuman(ctx context.Context, request Request) (Result, error) {
	if g.human == nil {
		return Result{Decision: DecisionCancelled, DecidedBy: "gate", Reason: "human approval is unavailable"}, nil
	}
	result, err := g.human.RequestApproval(ctx, request)
	if err != nil {
		return Result{Decision: DecisionCancelled, DecidedBy: "user", Reason: err.Error()}, nil
	}
	switch result.Decision {
	case DecisionAllowOnce, DecisionRejectOnce, DecisionCancelled:
	default:
		return Result{Decision: DecisionCancelled, DecidedBy: "user", Reason: "invalid approval response"}, nil
	}
	return result, nil
}
