// Package proc starts and ends processes: the process-tree kill is shared by
// the shell tool and the jobs that outlive their calls.
package proc

import (
	"os/exec"
)

// Configure asks the OS to give the command its own process group, so a tree
// can be ended as one.
func Configure(cmd *exec.Cmd) { configure(cmd) }
