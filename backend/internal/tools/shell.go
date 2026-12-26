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

func ShellNameForOS(goos string) string {
	switch goos {
	case "windows":
		return "pwsh"
	case "darwin":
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
			"Execute a %s command in the current working directory. Returns stdout and stderr. Output is truncated to the last %d lines or %dKB (whichever is hit first); when truncated, the full output is saved to a file whose path is reported. A command the timeout gives up on keeps running in the background. Optionally provide a timeout in seconds.",
			s.name, defaultMaxShellLines, defaultMaxShellBytes/1024,
		),
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "Shell command to execute"},
    "timeout": {"type": "number", "description": "Timeout in seconds (optional, no default timeout)"}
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
			if jobID, promoteErr := env.Jobs.Promote(env.SessionID, args.Command, outputPath, cmd, done); promoteErr == nil {
				// The job's own monitor waits for the end and keeps the
				// output; this call only reports the handover.
				return Result{
					Text:    fmt.Sprintf("Command timed out after %g seconds. It is still running as background job %s. The jobs tool can read its output or stop it.", timeout.Seconds(), jobID),
					Outcome: &Outcome{Kind: OutcomeTimedOut},
				}, nil
			}
		}
		_ = proc.KillTree(cmd)
		<-done
		return s.finish(env, outputPath, fmt.Errorf("the command timed out after %g seconds", timeout.Seconds()))
	case <-ctx.Done():
		_ = proc.KillTree(cmd)
		<-done
		output.Close()
		text, _ := s.collected(env, outputPath)
		text = appendStatus(text, "Command aborted")
		return Result{Text: text, IsError: true, Outcome: &Outcome{Kind: OutcomeAborted}}, nil
	}
}

// finish answers a command that came to an end on its own. Whether it
// succeeded says so in the outcome, not by guessing from the output.
func (s *ShellTool) finish(env *Environment, outputPath string, waitErr error) (Result, error) {
	text, outcome := s.collected(env, outputPath)
	if waitErr == nil {
		return Result{Text: text, Outcome: outcome}, nil
	}
	var exitError *exec.ExitError
	if errors.As(waitErr, &exitError) {
		if exitError.ExitCode() == 0 {
			return Result{Text: text, Outcome: outcome}, nil
		}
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
			return appendStatus(text, fmt.Sprintf("[Output truncated to the last %d lines or %dKB. Full output: %s]", defaultMaxShellLines, defaultMaxShellBytes/1024, spilled)), &Outcome{Kind: OutcomeCompleted}
		}
		return appendStatus(text, fmt.Sprintf("[Output truncated to the last %d lines or %dKB.]", defaultMaxShellLines, defaultMaxShellBytes/1024)), &Outcome{Kind: OutcomeCompleted}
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
		return 0, fmt.Errorf("Invalid timeout: must be a finite number of seconds")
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
