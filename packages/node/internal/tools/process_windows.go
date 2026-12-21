//go:build windows

package tools

import (
	"os/exec"
	"strconv"
)

func configureCommand(*exec.Cmd) {}

func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run()
	return cmd.Process.Kill()
}
