package agent

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

const (
	// streamIdleTimeout ends a call whose stream stopped sending events. A
	// quiet stream never comes back on its own.
	streamIdleTimeout = 5 * time.Minute
	// maxOverflowRecoveries bounds how often one turn compacts to get a call
	// back under the model's context limit. More would spend unbounded
	// tokens on a request that may simply be too big.
	maxOverflowRecoveries = 2
)

// RetryPolicy paces the retries of one model call.
type RetryPolicy struct {
	// MaxRetries bounds the retries, the first try not counted. Three
	// retries ride out a busy provider without hiding an outage.
	MaxRetries int
	BaseDelay  time.Duration
	MaxDelay   time.Duration
}

// defaultRetry is the pacing a turn gets without saying otherwise.
var defaultRetry = RetryPolicy{MaxRetries: 3, BaseDelay: time.Second, MaxDelay: 30 * time.Second}

// retryDelay spaces the attempts out exponentially and jitters them, so
// simultaneous callers do not line up to hit the provider together.
func retryDelay(policy RetryPolicy, attempt int) time.Duration {
	delay := policy.BaseDelay << (attempt - 1)
	if delay <= 0 || delay > policy.MaxDelay {
		delay = policy.MaxDelay
	}
	jittered := time.Duration(float64(delay) * (0.8 + 0.4*rand.Float64()))
	if jittered > policy.MaxDelay {
		return policy.MaxDelay
	}
	return jittered
}

// recordRetry puts a retry where the record can show it. A summary call keeps
// its retries to itself: it is not part of the conversation.
func (a *Agent) recordRetry(ctx context.Context, session *Session, attempt int, delay time.Duration, cause error) error {
	return a.record(ctx, session, Event{
		Kind:    EventRetry,
		Text:    fmt.Sprintf("Model call failed: %v. Trying again in %s.", cause, delay),
		Attempt: attempt,
		DelayMS: delay.Milliseconds(),
	})
}

// stoppedByContext says a length-stopped call ran out of context window
// rather than output room. The input alone reaching the window changes what
// the caller should do: refuse the calls, or compact and try again.
func stoppedByContext(session *Session, request model.Request, response *model.Response, limits *model.Capabilities) bool {
	if limits == nil || limits.ContextWindow <= 0 {
		return false
	}
	if response.Usage.InputTokens > 0 && float64(response.Usage.InputTokens) >= 0.99*float64(limits.ContextWindow) {
		return true
	}
	return float64(session.contextTokens(request)) >= float64(limits.ContextWindow)
}

// recoverOverflow compacts the context so a call the model refused as full can
// be tried again. It says false when the context is already at its shortest.
func (a *Agent) recoverOverflow(ctx context.Context, session *Session, request model.Request, limits *model.Capabilities) (bool, error) {
	messages := contextMessages(session)
	keep := a.keptWindow(messages)
	// One message is already the shortest form there is, such as an earlier
	// summary.
	if keep < 2 {
		return false, nil
	}
	return true, a.compact(ctx, session, request, limits, slices.Clone(messages[keep:]))
}

// refuseTruncatedCalls answers every call a length-stopped response made
// without running it. The output limit cut the arguments partway, so an
// executed fraction could write, edit, or shell on half an instruction.
func (a *Agent) refuseTruncatedCalls(ctx context.Context, session *Session, calls []model.ToolCall) error {
	for _, call := range calls {
		if call.ID == "" {
			call.ID = fmt.Sprintf("call-%d-%d", session.Turn, len(session.Messages))
		}
		if err := a.record(ctx, session, Event{
			Kind:       EventToolCall,
			ToolCallID: call.ID,
			ToolName:   call.Name,
			ToolInput:  call.Arguments,
		}); err != nil {
			return err
		}
		result := toolAnswer{Result: tools.Result{
			Text:    fmt.Sprintf("Tool call %q was not executed: the response hit the output token limit, so its arguments may be truncated. Make the call again with complete arguments; if they are long, split the work into several smaller calls.", call.Name),
			IsError: true,
		}}
		if err := a.answerToolCall(ctx, session, call, result, "failed"); err != nil {
			return err
		}
	}
	return nil
}
