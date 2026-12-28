package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/proc"
)

const (
	defaultMaxShellLines = 2000
	defaultMaxShellBytes = 50 * 1024
	maxShellTimeoutSecs  = 2147483.647
)

type ShellTool struct {
	name string
}

func NewShellTool(name string) (*ShellTool, error) {
	switch name {
	case "bash", "pwsh", "zsh":
		return &ShellTool{name: name}, nil
	default:
		return nil, fmt.Errorf("unsupported shell tool %q", name)
	}
}

// ShellNameForOS takes one of the domain's names of a system.
func ShellNameForOS(hostOS string) string {
	switch hostOS {
	case domain.Windows:
		return "pwsh"
	case domain.MacOS:
		return "zsh"
	default:
		return "bash"
	}
}

func (s *ShellTool) Name() string { return s.name }

func (s *ShellTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name: s.name,
		Description: fmt.Sprintf(
			"Run a %s command and return its stdout and stderr together. Every call is a new process in the working directory: a changed directory or variable does not carry over to the next call, and nothing can be typed into a prompt. Of output over %dKB only the end is returned, with the path of a file that holds all of it. A command still running at its timeout moves to the background: you are told when it ends, and the jobs tool can read its output or stop it. Before you delete or move something by a computed path, check what the path resolves to.",
			s.name, defaultMaxShellBytes/1024,
		),
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "The command to run"},
    "timeout": {"type": "number", "description": "Seconds to wait before the command moves to the background. Without it the call waits until the command ends, so set it for anything that takes long or may not end on its own, such as a server or a watcher."}
  },
  "required": ["command"],
  "additionalProperties": false
}`),
	}
}

type shellArgs struct {
	Command string   `json:"command"`
	Timeout *float64 `json:"timeout"`
}

func (s *ShellTool) ApprovalRequest(call model.ToolCall) (approval.Request, bool) {
	var args shellArgs
	if err := json.Unmarshal(call.Arguments, &args); err != nil || strings.TrimSpace(args.Command) == "" {
		return approval.Request{}, false
	}
	return approval.Request{
		ToolName: s.name,
		Title:    args.Command,
		Command:  args.Command,
		Options: []approval.Option{
			{OptionID: "allow_once", Name: "Allow", Kind: "allow_once"},
			{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
		},
	}, true
}

func (s *ShellTool) Execute(ctx context.Context, raw json.RawMessage, env *Environment) (Result, error) {
	var args shellArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Text: fmt.Sprintf("Invalid %s arguments: %v", s.name, err), IsError: true}, nil
	}
	if strings.TrimSpace(args.Command) == "" {
		return Result{Text: "Command is required", IsError: true}, nil
	}
	timeout, err := resolveShellTimeout(args.Timeout)
	if err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}
	path, err := exec.LookPath(s.name)
	if err != nil {
		return Result{Text: fmt.Sprintf("Could not find %s: %v", s.name, err), IsError: true}, nil
	}
	output, err := shellOutput(env)
	if err != nil {
		return Result{Text: fmt.Sprintf("Could not prepare the output file: %v", err), IsError: true}, nil
	}
	outputPath := output.Name()
	cmd := exec.Command(path, shellArgv(s.name, args.Command)...)
	cmd.Dir = env.Cwd
	cmd.Env = os.Environ()
	proc.Configure(cmd)
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Start(); err != nil {
		output.Close()
		os.Remove(outputPath)
		return Result{Text: fmt.Sprintf("Could not start %s: %v", s.name, err), IsError: true}, nil
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var timeoutChannel <-chan time.Time
	var timer *time.Timer
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		timeoutChannel = timer.C
	}

	var waitErr error
	select {
	case waitErr = <-done:
		output.Close()
		return s.finish(env, outputPath, waitErr)
	case <-timeoutChannel:
		output.Close()
		if env.Jobs != nil {
			// Read before the handover: the job moves the file when it ends.
			soFar := outputSoFar(outputPath)
			if jobID, promoteErr := env.Jobs.Promote(env.SessionID, args.Command, outputPath, cmd, done); promoteErr == nil {
				// The job's own monitor waits for the end and keeps the
				// output; this call only reports the handover.
				status := fmt.Sprintf("Command timed out after %g seconds and is still running as background job %s. Do not start it again. You will be told when it ends; use the jobs tool to read its output before that or to stop it.", timeout.Seconds(), jobID)
				if soFar != "" {
					status = "[Above is the end of the output so far.]\n" + status
				}
				return Result{
					Text:    appendStatus(soFar, status),
					Outcome: &Outcome{Kind: OutcomeTimedOut},
				}, nil
			}
		}
		_ = proc.KillTree(cmd)
		<-done
		return s.finish(env, outputPath, fmt.Errorf("Command timed out after %g seconds and was stopped. What it did until then remains.", timeout.Seconds()))
	case <-ctx.Done():
		_ = proc.KillTree(cmd)
		<-done
		output.Close()
		text, _ := s.collected(env, outputPath)
		text = appendStatus(text, "Command stopped because the turn was cancelled. What it did until then remains.")
		return Result{Text: text, IsError: true, Outcome: &Outcome{Kind: OutcomeAborted}}, nil
	}
}

// finish answers a command that came to an end on its own. Whether it
// succeeded says so in the outcome, not by guessing from the output.
func (s *ShellTool) finish(env *Environment, outputPath string, waitErr error) (Result, error) {
	text, outcome := s.collected(env, outputPath)
	var exitError *exec.ExitError
	isExit := errors.As(waitErr, &exitError)
	if waitErr == nil || (isExit && exitError.ExitCode() == 0) {
		if text == "" {
			text = "(the command succeeded without output)"
		}
		return Result{Text: text, Outcome: outcome}, nil
	}
	if isExit {
		code := exitError.ExitCode()
		return Result{
			Text:    appendStatus(text, fmt.Sprintf("Command exited with code %d", code)),
			IsError: true,
			Outcome: &Outcome{Kind: OutcomeFailed, ExitCode: &code},
		}, nil
	}
	return Result{
		Text:    appendStatus(text, waitErr.Error()),
		IsError: true,
		Outcome: &Outcome{Kind: OutcomeFailed},
	}, nil
}

// collected returns the command's output: inline while it fits, and a tail
// with the spill's path once it does not. The spill file is the whole output,
// so nothing the command said is lost. The file is moved before it is read:
// Windows refuses a rename while a handle is open, and the reading handle
// would be one.
func (s *ShellTool) collected(env *Environment, outputPath string) (string, *Outcome) {
	info, err := os.Stat(outputPath)
	if err != nil {
		return fmt.Sprintf("Could not size the command's output: %v", err), &Outcome{Kind: OutcomeFailed}
	}
	size := info.Size()
	if size > defaultMaxShellBytes {
		spilled := ""
		if env.Spills != nil {
			if moved, spillErr := env.Spills.Adopt(outputPath, env.SessionID, "shell-output"); spillErr == nil {
				spilled = moved
				outputPath = moved
			}
		}
		file, err := os.Open(outputPath)
		if err != nil {
			return fmt.Sprintf("Could not read the command's output: %v", err), &Outcome{Kind: OutcomeFailed}
		}
		defer file.Close()
		text := tailOf(file, size)
		text = truncateShellLines(text)
		if spilled != "" {
			return appendStatus(text, fmt.Sprintf("[Only the end of the output is shown. Full output: %s]", spilled)), &Outcome{Kind: OutcomeCompleted}
		}
		return appendStatus(text, "[Only the end of the output is shown, and the rest was not kept. Narrow the command to see more.]"), &Outcome{Kind: OutcomeCompleted}
	}
	file, err := os.Open(outputPath)
	if err != nil {
		return fmt.Sprintf("Could not read the command's output: %v", err), &Outcome{Kind: OutcomeFailed}
	}
	data := make([]byte, size)
	_, readErr := file.ReadAt(data, 0)
	// Close before removing: Windows will not remove a file a handle holds.
	file.Close()
	if readErr != nil && readErr != io.EOF {
		return fmt.Sprintf("Could not read the command's output: %v", readErr), &Outcome{Kind: OutcomeFailed}
	}
	os.Remove(outputPath)
	return strings.TrimRight(string(data), "\n"), &Outcome{Kind: OutcomeCompleted}
}

// outputSoFar reads the end of what a running command has written. It is empty
// when there is nothing to show: the job still has the whole output.
func outputSoFar(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ""
	}
	return truncateShellLines(tailOf(file, info.Size()))
}

// tailOf reads the last maxShellBytes of an open file, minding the UTF-8
// cut.
func tailOf(file *os.File, size int64) string {
	readFrom := size - defaultMaxShellBytes
	if readFrom < 0 {
		readFrom = 0
	}
	data := make([]byte, size-readFrom)
	if _, err := file.ReadAt(data, readFrom); err != nil && err != io.EOF {
		return ""
	}
	text := string(data)
	for len(text) > 0 && !utf8.ValidString(text) {
		text = text[1:]
	}
	return strings.TrimRight(text, "\n")
}

// truncateShellLines keeps the last lines of an already byte-limited tail.
func truncateShellLines(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) > defaultMaxShellLines {
		return strings.Join(lines[len(lines)-defaultMaxShellLines:], "\n")
	}
	return text
}

// shellOutput makes the file the command writes to: in the session's spill
// directory when there is one, so the finished file can be moved into place
// by a rename, and in the system's temporary area when there is not.
func shellOutput(env *Environment) (*os.File, error) {
	if env.Spills != nil && env.SessionID != "" {
		return env.Spills.TempFile(env.SessionID, "shell")
	}
	return os.CreateTemp("", "pi-nest-shell-")
}

func resolveShellTimeout(value *float64) (time.Duration, error) {
	if value == nil {
		return 0, nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value <= 0 {
		return 0, fmt.Errorf("Invalid timeout: must be a number of seconds greater than 0")
	}
	if *value > maxShellTimeoutSecs {
		return 0, fmt.Errorf("Invalid timeout: maximum is %g seconds", maxShellTimeoutSecs)
	}
	return time.Duration(*value * float64(time.Second)), nil
}

func shellArgv(name, command string) []string {
	switch name {
	case "pwsh":
		return []string{"-NoProfile", "-NonInteractive", "-Command", command}
	default:
		return []string{"-lc", command}
	}
}

func appendStatus(text, status string) string {
	if text == "" {
		return status
	}
	return text + "\n\n" + status
}
