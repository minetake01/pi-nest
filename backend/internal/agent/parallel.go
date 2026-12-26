package agent

import (
	"context"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// maxParallelToolCalls is how many promised-safe calls run side by side.
const maxParallelToolCalls = 4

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

// executeCall runs one call. A tool's failure is its answer, not the turn's.
func (a *Agent) executeCall(ctx context.Context, call model.ToolCall, environment *tools.Environment) tools.Result {
	result, executeErr := a.options.Tools.Execute(ctx, call, environment)
	if executeErr != nil {
		result = tools.Result{Text: executeErr.Error(), IsError: true}
	}
	return result
}

// executeRun runs the run's calls side by side and returns their results in
// the order the model wrote the calls, whatever finished first.
func (a *Agent) executeRun(ctx context.Context, calls []model.ToolCall, environment *tools.Environment) []tools.Result {
	results := make([]tools.Result, len(calls))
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
