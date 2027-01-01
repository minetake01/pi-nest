package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// workOf is what the judge of a command may know about the session: also what a
// compaction took out of the context. A call without a result is left out, because
// it proves nothing: it may still be refused or fail.
func workOf(messages []model.Message) *approval.Work {
	work, calls := &approval.Work{}, map[string]model.ToolCall{}
	for _, message := range messages {
		said := []string{}
		for _, part := range message.Content {
			switch {
			case part.ToolCall != nil:
				calls[part.ToolCall.ID] = *part.ToolCall
			case part.ToolResult != nil:
				if call, ok := calls[part.ToolResult.ToolCallID]; ok {
					work.Steps = append(work.Steps, approval.Step{
						Tool: call.Name, Input: inputOf(call), Result: part.ToolResult.Text,
						Failed: part.ToolResult.IsError, Running: tools.LeftRunning(part.ToolResult.Text),
					})
				}
			case part.Type == model.ContentText:
				said = append(said, part.Text)
			}
		}
		if message.FromUser() && len(said) > 0 {
			work.Asked = strings.Join(said, "\n")
		}
	}
	return work
}

// inputOf is the command or the file of a call. What was written into the file
// says nothing about where it came from.
func inputOf(call model.ToolCall) string {
	var input struct {
		Command string  `json:"command"`
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	if json.Unmarshal(call.Arguments, &input) == nil {
		switch {
		case input.Command != "":
			return input.Command
		case input.Path != "" && input.Content != nil:
			return fmt.Sprintf("%s (%d bytes)", input.Path, len(*input.Content))
		case input.Path != "":
			return input.Path
		}
	}
	return string(call.Arguments)
}
