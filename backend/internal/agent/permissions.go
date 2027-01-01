package agent

import (
	"context"
	"fmt"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// maxParallelJudgements is how many calls are put to the judge side by side.
const maxParallelJudgements = 8

// settlePermissions says which calls may run, and answers those that were refused
// in results. The permissions are settled one by one, in the order the model wrote
// the calls, before anything runs: a call that may run beside its siblings still
// needs its own answer first. Only the judge looks at them side by side.
func (a *Agent) settlePermissions(ctx context.Context, session *Session, calls []model.ToolCall, results []toolAnswer) ([]bool, error) {
	requests := make([]*approval.Request, len(calls))
	var past *approval.Work
	for index, call := range calls {
		tool, _ := a.options.Tools.Get(call.Name)
		candidate, ok := tool.(tools.ApprovalCandidate)
		if !ok {
			continue
		}
		if request, needsApproval := candidate.ApprovalRequest(call); needsApproval {
			if past == nil {
				past = workOf(session.Messages)
			}
			work := *past
			for _, earlier := range calls[:index] {
				work.Pending = append(work.Pending, approval.Step{Tool: earlier.Name, Input: inputOf(earlier)})
			}
			request.RequestID, request.SessionID, request.Cwd, request.Work = call.ID, session.SessionID, session.Cwd, &work
			requests[index] = &request
		}
	}
	// A judgement that nobody waits for any more is given up.
	judging, stop := context.WithCancel(ctx)
	defer stop()
	verdicts := a.judgeEarly(judging, requests)

	allowed := make([]bool, len(calls))
	for index, request := range requests {
		allowed[index] = ctx.Err() == nil
		if request == nil || !allowed[index] {
			continue
		}
		request.Verdict = <-verdicts[index]
		authorization, err := a.authorize(ctx, *request)
		if err != nil {
			results[index].Result = tools.Result{Text: fmt.Sprintf("The call was not run, because asking for approval failed: %v", err), IsError: true}
			allowed[index] = false
			continue
		}
		if err := a.recordPermission(ctx, session, *request, authorization); err != nil {
			return nil, err
		}
		if authorization.Decision != approval.DecisionAllowOnce {
			allowed[index] = false
			// A turn cancelled while the question was open is no rejection;
			// runCalls answers it as cancelled.
			if ctx.Err() == nil {
				results[index].Result = tools.Result{Text: refusal(authorization), IsError: true}
			}
		}
	}
	return allowed, nil
}

// judgeEarly begins to judge all requests. Each gets one verdict, which is nil
// when there is none before the request itself is made.
func (a *Agent) judgeEarly(ctx context.Context, requests []*approval.Request) []chan *approval.Verdict {
	judge, _ := a.options.Approval.(approval.EarlyJudge)
	verdicts := make([]chan *approval.Verdict, len(requests))
	slots := make(chan struct{}, maxParallelJudgements)
	for index, request := range requests {
		if request == nil {
			continue
		}
		verdict := make(chan *approval.Verdict, 1)
		verdicts[index] = verdict
		if judge == nil {
			verdict <- nil
			continue
		}
		go func(request approval.Request) {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				verdict <- nil
				return
			}
			verdict <- judge.JudgeEarly(ctx, request)
		}(*request)
	}
	return verdicts
}
