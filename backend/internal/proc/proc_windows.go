//go:build windows

package proc

import (
	"os/exec"
	"strconv"

	"golang.org/x/sys/windows"
)

// utf8 is the number of the code page.
const utf8 = 65001

// configure sets the code page of the console that the command will share with
// this process. It does so for every command, because each of them can change it
// for all that follow. Without a console there is nothing to set.
func configure(*exec.Cmd) {
	_ = windows.SetConsoleCP(utf8)
	_ = windows.SetConsoleOutputCP(utf8)
}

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
