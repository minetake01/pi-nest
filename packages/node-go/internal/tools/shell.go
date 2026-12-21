package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/node-go/internal/approval"
	"github.com/minetake01/pi-nest/node-go/internal/model"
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
			"Execute a %s command in the current working directory. Returns stdout and stderr. Output is truncated to the last %d lines or %dKB (whichever is hit first). Optionally provide a timeout in seconds.",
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
	argv := shellArgv(s.name, args.Command)
	cmd := exec.Command(path, argv...)
	cmd.Dir = env.Cwd
	cmd.Env = os.Environ()
	configureCommand(cmd)
	output := &lockedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Start(); err != nil {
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
	case <-timeoutChannel:
		_ = killProcessTree(cmd)
		<-done
		text := truncateShellOutput(output.String())
		return Result{
			Text:    appendStatus(text, fmt.Sprintf("Command timed out after %g seconds", timeout.Seconds())),
			IsError: true,
		}, nil
	case <-ctx.Done():
		_ = killProcessTree(cmd)
		<-done
		text := truncateShellOutput(output.String())
		return Result{Text: appendStatus(text, "Command aborted"), IsError: true}, nil
	}

	text := truncateShellOutput(output.String())
	if waitErr == nil {
		return Result{Text: text}, nil
	}
	var exitError *exec.ExitError
	if errors.As(waitErr, &exitError) {
		if exitError.ExitCode() == 0 {
			return Result{Text: text}, nil
		}
		return Result{
			Text:    appendStatus(text, fmt.Sprintf("Command exited with code %d", exitError.ExitCode())),
			IsError: true,
		}, nil
	}
	return Result{Text: appendStatus(text, waitErr.Error()), IsError: true}, nil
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

func truncateShellOutput(text string) string {
	truncated := false
	if len(text) > defaultMaxShellBytes {
		text = text[len(text)-defaultMaxShellBytes:]
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[1:]
		}
		truncated = true
	}
	lines := strings.Split(text, "\n")
	if len(lines) > defaultMaxShellLines {
		text = strings.Join(lines[len(lines)-defaultMaxShellLines:], "\n")
		truncated = true
	}
	if truncated {
		return text + "\n\n[Output truncated to the last 2000 lines or 50KB.]"
	}
	return text
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
