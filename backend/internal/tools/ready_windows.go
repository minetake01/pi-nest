package tools

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/minetake01/pod-harness/backend/internal/proc"
	"github.com/minetake01/pod-harness/backend/internal/shell"
)

// waitForCommand makes PowerShell load what nearly every command needs, as long as
// there is time, and then run the one command it is given. The command arrives with its length, so that
// one that was cut off is never run. It runs as if it had been given to -Command:
// in the global scope, without variables of this script, and with exit code 1 when
// its last statement failed.
const waitForCommand = `. (& {
	$pipe = [IO.Pipes.AnonymousPipeClientStream]::new('In', '%d')
	$head = [byte[]]::new(4)
	$coming = $pipe.ReadAsync($head, 0, 4)
	if (!$coming.IsCompleted) { Import-Module "$PSHOME/Modules/Microsoft.PowerShell.Management" }
	if (!$coming.IsCompleted) { Import-Module "$PSHOME/Modules/Microsoft.PowerShell.Utility" }
	if (!$coming.IsCompleted) { Get-Item $PSHOME | Select-Object Name | Out-String | Out-Null }
	try {
		if ($coming.GetAwaiter().GetResult() -ne 4) { exit 1 }
		$bytes = [byte[]]::new([BitConverter]::ToInt32($head, 0))
		$pipe.ReadExactly($bytes, 0, $bytes.Length)
	} catch { exit 1 }
	$pipe.Dispose()
	$command = [Text.Encoding]::UTF8.GetString($bytes)
	try { $alone = [scriptblock]::Create($command) } catch { throw $_.Exception.InnerException }
	# The empty line ends a command whose last character continues the line. Nothing
	# can follow a command that is made of named blocks.
	try { [scriptblock]::Create($command + "` + "`n`n" + `if (!` + "`" + `$?) { exit 1 }") } catch { $Error.Clear(); $alone }
})`

// waits says whether the shell is started before it gets its command.
func (s *ShellTool) waits() bool { return s.name == shell.Pwsh }

// expectCommand makes cmd, before its start, a shell that waits. The command goes
// into the first file; the second is the shell's own end and is closed after the
// start. Standard input stays empty: programs such as rg read it when it is a pipe.
func expectCommand(cmd *exec.Cmd) (commands, theirs *os.File, err error) {
	theirs, commands, err = os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	handle := windows.Handle(theirs.Fd())
	if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		theirs.Close()
		commands.Close()
		return nil, nil, err
	}
	cmd.Args = append(cmd.Args, shell.Arguments(shell.Pwsh, fmt.Sprintf(waitForCommand, handle))...)
	// No other process gets the handle: Go passes on only what is named.
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(handle)}}
	return commands, theirs, nil
}

// give lets a shell that waits run its command.
func (s *startedShell) give(command string) {
	// Another command may have changed the console since the start.
	proc.Configure(s.cmd)
	message := binary.LittleEndian.AppendUint32(nil, uint32(len(command)))
	message = append(message, command...)
	go func() {
		// A shell that still loads reads later. If it ends before, so does this,
		// and its end is the answer to the call.
		_, _ = s.commands.Write(message)
		s.commands.Close()
	}()
}
