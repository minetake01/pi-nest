package tools

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/spill"
)

func readyShell(t *testing.T) (*ShellTool, *Environment, string) {
	t.Helper()
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip(err)
	}
	tool, _ := NewShellTool("pwsh")
	root := filepath.Join(t.TempDir(), "spills")
	spills, err := spill.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvironment(t)
	env.Spills, env.SessionID, env.Ready = spills, "s", &ReadyShells{}
	t.Cleanup(env.Ready.Close)
	return tool, env, root
}

func waitingShell(t *testing.T, env *Environment) *startedShell {
	t.Helper()
	shell := env.Ready.take()
	if shell == nil {
		t.Fatal("no shell waits")
	}
	return shell
}

func leftFiles(t *testing.T, root string) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

// A command has to come to the same as with -Command.
func TestAReadyShellRunsACommandLikeAnyOther(t *testing.T) {
	tool, env, _ := readyShell(t)
	for _, command := range []string{
		"Write-Output 日本語✓",
		"'bad'; exit 3",
		"'x'; cmd /c exit 5",
		"cmd /c exit 5; 'x'",
		"Get-Item nope",
		"Get-Item nope; 'after'",
		"'a'; throw 'boom'",
		"$x = 1\nGet-Item nope",
		"'a'\nfoo(\n",
		"nosuchcmd -x",
		"Get-Item nope `",
		"'a' # comment",
		"param($a = 4) $a",
		"begin { 'b' } end { 'e' }",
		"using namespace System.Text\n[StringBuilder]::new('q').ToString()",
		"'a'; return; 'b'",
		"$x = 1; function f { $script:x++; $global:x++ }; f; $x",
		"\"[$LASTEXITCODE][$?][$($Error.Count)][$PSScriptRoot][$args]\"",
		"(Get-Variable | ForEach-Object Name | Sort-Object) -join ','",
		"[Console]::In.ReadToEnd().Length",
		"[pscustomobject]@{ A = 1; B = 'two' }",
	} {
		done := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", command)
		done.Dir, done.Env = env.Cwd, append(os.Environ(), "NO_COLOR=1", "PYTHONUTF8=1")
		output, err := done.CombinedOutput()
		tool.Prepare(env)
		result := executeTool(t, tool, env, mustJSON(t, map[string]any{"command": command}))
		want := strings.TrimSpace(strings.ReplaceAll(string(output), "\r\n", "\n"))
		if result.IsError != (err != nil) || !strings.Contains(result.Text, want) {
			t.Errorf("%q\n  ready: %+v\n  -Command: %q, %v", command, result, want, err)
		}
	}
}

func TestAReadyShellRunsNothingUntilItGetsAWholeCommand(t *testing.T) {
	tool, env, root := readyShell(t)
	marker := filepath.Join(env.Cwd, "ran")
	command := "New-Item '" + marker + "'"
	for _, message := range [][]byte{
		// The node is gone, before the command or in the middle of it.
		{},
		append(binary.LittleEndian.AppendUint32(nil, uint32(len(command)+1)), command...),
	} {
		tool.Prepare(env)
		shell := waitingShell(t, env)
		if _, err := shell.commands.Write(message); err != nil {
			t.Fatal(err)
		}
		shell.commands.Close()
		select {
		case err := <-shell.done:
			if err == nil {
				t.Error("a shell without a command says that it succeeded")
			}
		case <-time.After(20 * time.Second):
			_ = shell.cmd.Process.Kill()
			t.Fatal("the shell stays although nobody can give it a command")
		}
		shell.forget()
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a command that was cut off has run")
	}
	if left := leftFiles(t, root); left != 0 {
		t.Errorf("%d files are left", left)
	}
}

func TestReadyShellsAreFewAndEndWithTheTurn(t *testing.T) {
	tool, env, root := readyShell(t)
	for range maxReadyShells + 3 {
		tool.Prepare(env)
	}
	if waiting := len(env.Ready.waiting); waiting != maxReadyShells {
		t.Fatalf("%d shells wait", waiting)
	}
	shell := waitingShell(t, env)
	env.Ready.waiting = append(env.Ready.waiting, make(chan *startedShell, 1))
	env.Ready.waiting[len(env.Ready.waiting)-1] <- shell
	env.Ready.Close()
	if shell.cmd.ProcessState == nil {
		t.Error("a shell outlives the turn")
	}
	if left := leftFiles(t, root); left != 0 {
		t.Errorf("%d files are left", left)
	}
	tool.Prepare(env)
	if len(env.Ready.waiting) != 0 {
		t.Error("a shell was started after the turn")
	}
}

func TestAShellThatEndedWhileItWaitedIsReplaced(t *testing.T) {
	tool, env, _ := readyShell(t)
	tool.Prepare(env)
	shell := waitingShell(t, env)
	_ = shell.cmd.Process.Kill()
	shell.done <- <-shell.done
	ready := make(chan *startedShell, 1)
	ready <- shell
	env.Ready.waiting = append(env.Ready.waiting, ready)
	if result := executeTool(t, tool, env, `{"command":"'hello'"}`); result.IsError || result.Text != "hello" {
		t.Fatalf("result = %+v", result)
	}
}
