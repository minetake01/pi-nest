// Package proc starts and ends processes: the process-tree kill is shared by
// the shell tool and the jobs that outlive their calls.
package proc

import (
	"os/exec"
)

// Configure prepares a command right before its start. On Unix it gets its own
// process group, so a tree can be ended as one. On Windows its console is set to
// UTF-8, which is what its output is read as.
func Configure(cmd *exec.Cmd) { configure(cmd) }
