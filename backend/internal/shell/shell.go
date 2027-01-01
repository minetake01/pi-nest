// Package shell says which shell runs the commands on a system, and how it is
// started: for the commands of an agent and for those that install a skill.
package shell

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/proc"
)

const (
	Bash = "bash"
	Pwsh = "pwsh"
	Zsh  = "zsh"
)

// For takes one of the domain's names of a system.
func For(hostOS string) string {
	switch hostOS {
	case domain.Windows:
		return Pwsh
	case domain.MacOS:
		return Zsh
	default:
		return Bash
	}
}

// Known says whether name is one of the shells.
func Known(name string) bool { return name == Bash || name == Pwsh || name == Zsh }

// Arguments make the shell run a command and end.
func Arguments(name, command string) []string {
	if name == Pwsh {
		return []string{"-NoProfile", "-NonInteractive", "-Command", command}
	}
	return []string{"-lc", command}
}

// Prepare makes the process of a shell that is not started yet. Its arguments are
// for the caller to add.
func Prepare(name, folder string) (*exec.Cmd, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, fmt.Errorf("Could not find %s: %v", name, err)
	}
	cmd := exec.Command(path)
	cmd.Dir = folder
	// On Windows, Python before 3.15 writes to a file in the system's code page
	// and fails at a character that is not in it. It comes first, so that a value
	// set on this PC wins.
	cmd.Env = append([]string{"PYTHONUTF8=1"}, os.Environ()...)
	// Nobody sees the colors, and not every program notices that by itself.
	cmd.Env = append(cmd.Env, "NO_COLOR=1")
	proc.Configure(cmd)
	return cmd, nil
}

// Run runs a command to its end and returns what it wrote. When ctx ends, so does
// the command with everything it started.
func Run(ctx context.Context, name, folder, command string, env ...string) ([]byte, error) {
	cmd, err := Prepare(name, folder)
	if err != nil {
		return nil, err
	}
	cmd.Args = append(cmd.Args, Arguments(name, command)...)
	cmd.Env = append(cmd.Env, env...)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	// What the command left running can hold its output open.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("Could not start %s: %v", name, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = proc.KillTree(cmd) })
	defer stop()
	if err = cmd.Wait(); ctx.Err() != nil {
		err = ctx.Err()
	}
	return output.Bytes(), err
}
