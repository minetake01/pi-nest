//go:build !windows

package tools

import (
	"errors"
	"os"
	"os/exec"
)

// waits says whether the shell is started before it gets its command. The shells
// of these systems start fast enough.
func (s *ShellTool) waits() bool { return false }

func expectCommand(*exec.Cmd) (commands, theirs *os.File, err error) {
	return nil, nil, errors.ErrUnsupported
}

func (s *startedShell) give(string) {}
