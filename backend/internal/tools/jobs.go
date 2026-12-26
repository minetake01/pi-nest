package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

// JobsTool looks in on the commands that outlived their calls.
type JobsTool struct{}

func (JobsTool) Name() string { return "jobs" }

func (JobsTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        "jobs",
		Description: "Follow up on shell commands that moved to the background at their timeout. list shows every job on this machine with its status, including jobs of other sessions: stop only those you started. output returns the end of a job's output and its status. stop ends a job and all processes it started. When a job you started ends, you are told automatically, with the end of its output, even after your final answer: do not wait or poll for it. Go on with work that does not need it, or end your turn and say what is still running.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {"type": "string", "enum": ["list", "output", "stop"]},
    "id": {"type": "string", "description": "The job id, such as job-1. Required for output and stop."},
    "tail": {"type": "number", "description": "For output: how many bytes to return from the end. Defaults to 10000."}
  },
  "required": ["action"],
  "additionalProperties": false
}`),
	}
}

type jobsArgs struct {
	Action string   `json:"action"`
	ID     string   `json:"id"`
	Tail   *float64 `json:"tail"`
}

// ApprovalRequest gates the stop: reading a job is a look, ending one is the
// caller's decision.
func (JobsTool) ApprovalRequest(call model.ToolCall) (approval.Request, bool) {
	var args jobsArgs
	if err := json.Unmarshal(call.Arguments, &args); err != nil || args.Action != "stop" {
		return approval.Request{}, false
	}
	return approval.Request{
		ToolName:    "jobs",
		Title:       "Stop background job " + args.ID,
		Description: "Ends a shell command that an agent started earlier on this machine, with all processes it started.",
		Command:     "jobs stop " + args.ID,
		Options: []approval.Option{
			{OptionID: "allow_once", Name: "Allow", Kind: "allow_once"},
			{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
		},
	}, true
}

// ConcurrencySafe promises the reads may run beside their siblings; a stop
// changes the world and runs alone.
func (JobsTool) ConcurrencySafe(raw json.RawMessage) bool {
	var args jobsArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return false
	}
	return args.Action == "list" || args.Action == "output"
}

func (JobsTool) Execute(_ context.Context, raw json.RawMessage, env *Environment) (Result, error) {
	var args jobsArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Text: fmt.Sprintf("Invalid jobs arguments: %v", err), IsError: true}, nil
	}
	if env.Jobs == nil {
		return Result{Text: "Background jobs are not available in this session.", IsError: true}, nil
	}
	switch args.Action {
	case "list":
		jobs := env.Jobs.List()
		if len(jobs) == 0 {
			return Result{Text: "(no background jobs)"}, nil
		}
		lines := make([]string, 0, len(jobs))
		for _, job := range jobs {
			lines = append(lines, fmt.Sprintf("%s [%s] %s", job.ID, job.Status, job.Command))
		}
		return Result{Text: joinLines(lines)}, nil
	case "output":
		if args.ID == "" {
			return Result{Text: "output needs the id of a job. Use list to see the ids.", IsError: true}, nil
		}
		tail := int64(10000)
		if args.Tail != nil && *args.Tail > 0 {
			tail = int64(*args.Tail)
		}
		text, outputPath, status, err := env.Jobs.Output(env.SessionID, args.ID, tail)
		if err != nil {
			return Result{Text: err.Error(), IsError: true}, nil
		}
		if outputPath != "" {
			text = appendStatus(text, fmt.Sprintf("[Job %s: %s. Full output: %s]", args.ID, status, outputPath))
		}
		return Result{Text: text}, nil
	case "stop":
		if args.ID == "" {
			return Result{Text: "stop needs the id of a job. Use list to see the ids.", IsError: true}, nil
		}
		stillRunning, err := env.Jobs.Stop(env.SessionID, args.ID)
		if err != nil {
			return Result{Text: err.Error(), IsError: true}, nil
		}
		if !stillRunning {
			return Result{Text: fmt.Sprintf("Job %s had already finished.", args.ID)}, nil
		}
		return Result{Text: fmt.Sprintf("Stopping job %s and everything it left running.", args.ID)}, nil
	default:
		return Result{Text: fmt.Sprintf("Unknown jobs action %q. The actions are list, output and stop.", args.Action), IsError: true}, nil
	}
}

func joinLines(lines []string) string {
	joined := ""
	for index, line := range lines {
		if index > 0 {
			joined += "\n"
		}
		joined += line
	}
	return joined
}
