package approval

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/shell"
)

//go:embed harmless.ps1
var harmlessScript string

const (
	// A parser that has to start takes half a second, later answers milliseconds.
	rulesTimeout = 5 * time.Second
	// The parser takes memory, so it ends when nobody has asked for a while.
	rulesIdle = 10 * time.Minute
)

// Rules tell from its form that a PowerShell command does no harm, so that no model
// has to be asked. They read it with PowerShell's own parser, in a process that stays.
// What they do not know, they leave to the judge.
type Rules struct {
	mu     sync.Mutex
	parser *parser
	idle   *time.Timer
	// asked counts the questions, so that an old timer ends no parser in use.
	asked  int
	closed bool
}

type parser struct {
	cmd     *exec.Cmd
	input   io.WriteCloser
	answers *bufio.Reader
}

// Harmless is also false when it cannot be told; an error says that the rules failed.
func (r *Rules) Harmless(ctx context.Context, request Request) (bool, error) {
	if r == nil || request.ToolName != shell.Pwsh || ctx.Err() != nil {
		return false, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false, nil
	}
	if r.parser == nil {
		started, err := startParser()
		if err != nil {
			return false, err
		}
		r.parser = started
	}
	if r.idle != nil {
		r.idle.Stop()
	}
	r.asked++
	parser, question := r.parser, r.asked
	late := time.AfterFunc(rulesTimeout, func() { _ = parser.cmd.Process.Kill() })
	answer, err := parser.ask(request.Command)
	if !late.Stop() && err == nil {
		err = context.DeadlineExceeded
	}
	if err != nil {
		r.end()
		return false, fmt.Errorf("the parser for commands: %w", err)
	}
	r.idle = time.AfterFunc(rulesIdle, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.asked == question {
			r.end()
		}
	})
	return answer == "harmless", nil
}

// RuledJudge asks the judge only about what the rules do not know.
type RuledJudge struct {
	Rules  *Rules
	Others Judge
	Logger func(string)
}

func (j *RuledJudge) Judge(ctx context.Context, request Request) (bool, string, error) {
	harmless, err := j.Rules.Harmless(ctx, request)
	if err != nil {
		j.Logger(fmt.Sprintf("[approval] %v", err))
	}
	if harmless {
		return true, "harmless by its form", nil
	}
	return j.Others.Judge(ctx, request)
}

func (r *Rules) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.idle != nil {
		r.idle.Stop()
	}
	r.end()
}

func (r *Rules) end() {
	if r.parser == nil {
		return
	}
	r.parser.input.Close()
	_ = r.parser.cmd.Process.Kill()
	_ = r.parser.cmd.Wait()
	r.parser = nil
}

func startParser() (*parser, error) {
	cmd, err := shell.Prepare(shell.Pwsh, "")
	if err != nil {
		return nil, err
	}
	cmd.Args = append(cmd.Args, shell.Arguments(shell.Pwsh, harmlessScript)...)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &parser{cmd: cmd, input: input, answers: bufio.NewReader(output)}, nil
}

func (p *parser) ask(command string) (string, error) {
	if _, err := io.WriteString(p.input, base64.StdEncoding.EncodeToString([]byte(command))+"\n"); err != nil {
		return "", err
	}
	answer, err := p.answers.ReadString('\n')
	return strings.TrimSpace(answer), err
}
