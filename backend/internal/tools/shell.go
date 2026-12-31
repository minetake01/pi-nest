package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/proc"
	"github.com/minetake01/pi-nest/backend/internal/termtext"
)

const (
	defaultMaxShellLines = 2000
	defaultMaxShellBytes = 50 * 1024
	maxShellTimeoutSecs  = 2147483.647
	// defaultShellTimeout keeps a command that hangs from holding up its turn. The
	// command goes on as a job, so a slow one loses nothing.
	defaultShellTimeout = 120 * time.Second
	// defaultSlowShell is the time from which a command's result says how long it
	// took. Below it, the time would not change what the model does next.
	defaultSlowShell = 10 * time.Second
)

type ShellTool struct {
	name string
	// timeout is for a call that names none.
	timeout time.Duration
	// slow is how long a command has to take for its result to say so.
	slow time.Duration
}

func NewShellTool(name string) (*ShellTool, error) {
	switch name {
	case "bash", "pwsh", "zsh":
		return &ShellTool{name: name, timeout: defaultShellTimeout, slow: defaultSlowShell}, nil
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
	encoding := ""
	if s.name == "pwsh" {
		encoding = " The console is already set to UTF-8: do not set [Console]::OutputEncoding yourself."
	}
	return model.ToolDefinition{
		Name: s.name,
		Description: fmt.Sprintf(
			"Run a %s command and return its stdout and stderr together. Every call is a new process in the working directory: a changed directory or variable does not carry over to the next call, and nothing can be typed into a prompt. Of output over %dKB only the end is returned, with the path of a file that holds all of it. Colors and other terminal control sequences are left out of what is returned. A command still running at its timeout moves to the background: you are told when it ends, and the jobs tool can read its output or stop it. Before you delete or move something by a computed path, check what the path resolves to.",
			s.name, defaultMaxShellBytes/1024,
		) + encoding,
		Parameters: json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "The command to run"},
    "timeout": {"type": "number", "description": "Seconds to wait before the command moves to the background. Defaults to %d. Set it lower for what does not end on its own, such as a server or a watcher, and higher when you cannot go on without the result of a command that takes longer."}
  },
  "required": ["command"],
  "additionalProperties": false
}`, int(s.timeout.Seconds()))),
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
	timeout, err := s.resolveTimeout(args.Timeout)
	if err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}
	shell := env.Ready.take()
	started := time.Now()
	if shell != nil {
		shell.give(args.Command)
	} else if shell, err = s.start(env, &args.Command); err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}
	cmd, output, done := shell.cmd, shell.output, shell.done
	outputPath := output.Name()
	unwatch := func() {}
	if env.Output != nil {
		unwatch = env.Output.Watch(env.SessionID, env.CallID, outputPath)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var waitErr error
	select {
	case waitErr = <-done:
		took := time.Since(started)
		unwatch()
		output.Close()
		return s.finish(env, outputPath, waitErr, took)
	case <-timer.C:
		output.Close()
		if env.Jobs != nil {
			// Read before the handover: the job moves the file when it ends.
			soFar, _ := lastOutput(outputPath)
			soFar = truncateShellLines(soFar)
			if jobID, promoteErr := env.Jobs.Promote(env.SessionID, env.CallID, args.Command, started, outputPath, cmd, done, unwatch); promoteErr == nil {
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
		unwatch()
		// The message has the time already.
		return s.finish(env, outputPath, fmt.Errorf("Command timed out after %g seconds and was stopped. What it did until then remains.", timeout.Seconds()), 0)
	case <-ctx.Done():
		_ = proc.KillTree(cmd)
		<-done
		unwatch()
		output.Close()
		text, _ := s.collected(env, outputPath)
		text = appendStatus(text, "Command stopped because the turn was cancelled. What it did until then remains.")
		return Result{Text: text, IsError: true, Outcome: &Outcome{Kind: OutcomeAborted}}, nil
	}
}

// Prepare starts a shell for a call that the model is still writing.
func (s *ShellTool) Prepare(env *Environment) {
	if env.Ready != nil && s.waits() {
		env.Ready.add(func() (*startedShell, error) { return s.start(env, nil) })
	}
}

// start starts the shell with its command, or one that waits for it when command
// is nil.
func (s *ShellTool) start(env *Environment, command *string) (*startedShell, error) {
	path, err := exec.LookPath(s.name)
	if err != nil {
		return nil, fmt.Errorf("Could not find %s: %v", s.name, err)
	}
	cmd := exec.Command(path)
	cmd.Dir = env.Cwd
	// On Windows, Python before 3.15 writes to a file in the system's code page
	// and fails at a character that is not in it. It comes first, so that a value
	// set on this PC wins.
	cmd.Env = append([]string{"PYTHONUTF8=1"}, os.Environ()...)
	// Nobody sees the colors, and not every program notices that by itself.
	cmd.Env = append(cmd.Env, "NO_COLOR=1")
	proc.Configure(cmd)
	shell := &startedShell{cmd: cmd, done: make(chan error, 1)}
	if command != nil {
		cmd.Args = append(cmd.Args, shellArgv(s.name, *command)...)
	} else {
		commands, theirs, err := expectCommand(cmd)
		if err != nil {
			return nil, fmt.Errorf("Could not prepare %s: %v", s.name, err)
		}
		defer theirs.Close()
		shell.commands = commands
	}
	if shell.output, err = shellOutput(env); err != nil {
		if shell.commands != nil {
			shell.commands.Close()
		}
		return nil, fmt.Errorf("Could not prepare the output file: %v", err)
	}
	cmd.Stdout, cmd.Stderr = shell.output, shell.output
	if err := cmd.Start(); err != nil {
		if shell.commands != nil {
			shell.commands.Close()
		}
		shell.output.Close()
		os.Remove(shell.output.Name())
		return nil, fmt.Errorf("Could not start %s: %v", s.name, err)
	}
	go func() { shell.done <- cmd.Wait() }()
	return shell, nil
}

// finish answers a command that came to an end on its own. Whether it
// succeeded says so in the outcome, not by guessing from the output. A command
// that took long says how long, so that the model can plan the next run.
func (s *ShellTool) finish(env *Environment, outputPath string, waitErr error, took time.Duration) (Result, error) {
	text, outcome := s.collected(env, outputPath)
	var exitError *exec.ExitError
	isExit := errors.As(waitErr, &exitError)
	if waitErr == nil || (isExit && exitError.ExitCode() == 0) {
		if text == "" {
			text = "(the command succeeded without output)"
		}
		if took >= s.slow {
			text = appendStatus(text, "Took "+Took(took))
		}
		return Result{Text: text, Outcome: outcome}, nil
	}
	if isExit {
		code := exitError.ExitCode()
		status := fmt.Sprintf("Command exited with code %d", code)
		if took >= s.slow {
			status += " after " + Took(took)
		}
		return Result{
			Text:    appendStatus(text, status),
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
	if info.Size() > defaultMaxShellBytes {
		spilled := ""
		if env.Spills != nil {
			if moved, spillErr := env.Spills.Adopt(outputPath, env.SessionID, "shell-output"); spillErr == nil {
				spilled = moved
				outputPath = moved
			}
		}
		text, err := lastOutput(outputPath)
		if err != nil {
			return fmt.Sprintf("Could not read the command's output: %v", err), &Outcome{Kind: OutcomeFailed}
		}
		text = truncateShellLines(text)
		if spilled != "" {
			return appendStatus(text, fmt.Sprintf("[Only the end of the output is shown. Full output: %s]", spilled)), &Outcome{Kind: OutcomeCompleted}
		}
		return appendStatus(text, "[Only the end of the output is shown, and the rest was not kept. Narrow the command to see more.]"), &Outcome{Kind: OutcomeCompleted}
	}
	text, err := lastOutput(outputPath)
	if err != nil {
		return fmt.Sprintf("Could not read the command's output: %v", err), &Outcome{Kind: OutcomeFailed}
	}
	os.Remove(outputPath)
	return text, &Outcome{Kind: OutcomeCompleted}
}

// lastOutput reads what a command has written, or the end of it, as plain text.
// The file is closed again: Windows does not remove or move an open one.
func lastOutput(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	text, err := termtext.ReadTail(file, info.Size(), defaultMaxShellBytes)
	return strings.TrimRight(text, "\n"), err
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

func (s *ShellTool) resolveTimeout(value *float64) (time.Duration, error) {
	if value == nil {
		return s.timeout, nil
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

// Took writes how long a command ran, to the second: 42s, 3m5s.
func Took(took time.Duration) string {
	return took.Round(time.Second).String()
}

func appendStatus(text, status string) string {
	if text == "" {
		return status
	}
	return text + "\n\n" + status
}
