package agent

import (
	"context"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// maxParallelToolCalls is how many promised-safe calls run side by side.
const maxParallelToolCalls = 4

// maxInlineTokens keeps a tool result out of the answer once its text alone
// would cost this much of the context. The tools that cap their own output
// stay under it; a tool that cannot know its size does not get to fill the
// context with one answer.
const maxInlineTokens = 16000

// planRuns groups the calls a response made: the calls that promised they can
// run beside their siblings and are allowed form runs that execute together;
// every other call runs alone. Runs keep the order the model wrote the calls
// in, so an exclusive call still happens at its own place.
func planRuns(calls []model.ToolCall, allowed []bool, registry *tools.Registry) [][]int {
	runs := make([][]int, 0, len(calls))
	for index := 0; index < len(calls); {
		if !allowed[index] || !registry.ConcurrencySafe(calls[index].Name, calls[index].Arguments) {
			runs = append(runs, []int{index})
			index++
			continue
		}
		end := index + 1
		for end < len(calls) && allowed[end] && registry.ConcurrencySafe(calls[end].Name, calls[end].Arguments) {
			end++
		}
		run := make([]int, 0, end-index)
		for i := index; i < end; i++ {
			run = append(run, i)
		}
		runs = append(runs, run)
		index = end
	}
	return runs
}

// toolAnswer is what a call came to, and when it ran; Ran is nil for a call
// that never did.
type toolAnswer struct {
	tools.Result
	Ran *model.Span
}

// executeCall runs one call. A tool's failure is its answer, not the turn's.
func (a *Agent) executeCall(ctx context.Context, call model.ToolCall, environment *tools.Environment) toolAnswer {
	own := *environment
	own.CallID = call.ID
	started := time.Now()
	result, executeErr := a.options.Tools.Execute(ctx, call, &own)
	ran := &model.Span{StartedAt: started, Duration: time.Since(started)}
	if executeErr != nil {
		result = tools.Result{Text: executeErr.Error(), IsError: true}
	}
	return toolAnswer{Result: a.spillResult(call, environment, result), Ran: ran}
}

// spillResult hands an oversized result to the spill store and answers with a
// bounded preview and the file's path instead. A save that fails changes
// nothing: a call that answered keeps its answer.
func (a *Agent) spillResult(call model.ToolCall, environment *tools.Environment, result tools.Result) tools.Result {
	if a.options.Spills == nil || result.IsError || result.Text == "" || textTokens(result.Text) <= maxInlineTokens {
		return result
	}
	spilled, err := a.options.Spills.Spill(environment.SessionID, call.Name+"-output", []byte(result.Text))
	if err != nil {
		return result
	}
	const keep = 12 * 1024
	text := result.Text
	head, tail := text[:keep], text[len(text)-keep:]
	for len(head) > 0 && !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}
	for len(tail) > 0 && !utf8.ValidString(tail) {
		tail = tail[1:]
	}
	omitted := len(text) - len(head) - len(tail)
	result.Text = head + fmt.Sprintf("\n\n[... %d bytes omitted here. Full result: %s. Read or search that file for the part you need. ...]\n\n", omitted, spilled) + tail
	return result
}

// executeRun runs the run's calls side by side and returns their results in
// the order the model wrote the calls, whatever finished first.
func (a *Agent) executeRun(ctx context.Context, calls []model.ToolCall, environment *tools.Environment) []toolAnswer {
	results := make([]toolAnswer, len(calls))
	sem := make(chan struct{}, maxParallelToolCalls)
	var group sync.WaitGroup
	for index := range calls {
		group.Add(1)
		sem <- struct{}{}
		go func(index int) {
			defer group.Done()
			defer func() { <-sem }()
			results[index] = a.executeCall(ctx, calls[index], environment)
		}(index)
	}
	group.Wait()
	return results
}
