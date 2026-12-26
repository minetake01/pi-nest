//go:build windows

package proc

import (
	"os/exec"
	"strconv"
)

func configure(*exec.Cmd) {}

// KillTree ends the command and everything it left running. The tree kill is
// the primary: with it done, the process itself is already gone, and a kill
// of the ended process would only report a denial.
func KillTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run(); err == nil {
		return nil
	}
	return cmd.Process.Kill()
}
