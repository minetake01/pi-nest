package tools

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

func testShell(t *testing.T) (string, string, string) {
	t.Helper()
	name := ShellNameForOS(domain.HostOS(runtime.GOOS))
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
	if name == "pwsh" {
		return name, "Write-Output 'hello'", "Write-Output 'bad'; exit 3"
	}
	return name, "printf 'hello'", "printf 'bad'; exit 3"
}

func TestShellToolRunsAndReportsExitCode(t *testing.T) {
	name, successCommand, failureCommand := testShell(t)
	tool, err := NewShellTool(name)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvironment(t)
	result := executeTool(t, tool, env, mustJSON(t, map[string]any{"command": successCommand}))
	if result.IsError || !strings.Contains(result.Text, "hello") {
		t.Fatalf("success result = %+v", result)
	}
	result = executeTool(t, tool, env, mustJSON(t, map[string]any{"command": failureCommand}))
	if !result.IsError || !strings.Contains(result.Text, "Command exited with code 3") {
		t.Fatalf("failure result = %+v", result)
	}
}

func TestOnlyASlowCommandSaysHowLongItTook(t *testing.T) {
	name, success, failure := testShell(t)
	tool, _ := NewShellTool(name)
	if tool.slow != 10*time.Second {
		t.Fatalf("slow = %s", tool.slow)
	}
	run := func(command string) string {
		return executeTool(t, tool, testEnvironment(t), mustJSON(t, map[string]any{"command": command})).Text
	}
	// Far above what the start of a shell takes on a busy PC.
	tool.slow = time.Hour
	if text := run(success); text != "hello" {
		t.Errorf("quick success = %q", text)
	}
	if text := run(failure); !strings.HasSuffix(text, "Command exited with code 3") {
		t.Errorf("quick failure = %q", text)
	}
	tool.slow = time.Second
	wait := "sleep 2; "
	if name == "pwsh" {
		wait = "Start-Sleep -Seconds 2; "
	}
	if text := run(wait + success); !regexp.MustCompile(`^hello\n\nTook \d+s$`).MatchString(text) {
		t.Errorf("slow success = %q", text)
	}
	if text := run(wait + failure); !regexp.MustCompile(`^bad\n\nCommand exited with code 3 after \d+s$`).MatchString(text) {
		t.Errorf("slow failure = %q", text)
	}
	if got := Took(185*time.Second + 300*time.Millisecond); got != "3m5s" {
		t.Errorf("Took = %q", got)
	}
}

func TestShellToolTimesOut(t *testing.T) {
	name, _, _ := testShell(t)
	tool, _ := NewShellTool(name)
	command := "sleep 5"
	if name == "pwsh" {
		command = "Start-Sleep -Seconds 5"
	}
	env := testEnvironment(t)
	result := executeTool(t, tool, env, mustJSON(t, map[string]any{"command": command, "timeout": 0.2}))
	if !result.IsError || !strings.Contains(result.Text, "timed out") {
		t.Fatalf("timeout result = %+v", result)
	}
}

func TestShellToolTimesOutWithoutBeingAskedTo(t *testing.T) {
	name, _, _ := testShell(t)
	tool, _ := NewShellTool(name)
	definition := tool.Definition()
	if !json.Valid(definition.Parameters) || !strings.Contains(string(definition.Parameters), "Defaults to 120.") {
		t.Fatalf("parameters = %s", definition.Parameters)
	}
	command := "sleep 5"
	if name == "pwsh" {
		command = "Start-Sleep -Seconds 5"
	}
	tool.timeout = 200 * time.Millisecond
	result := executeTool(t, tool, testEnvironment(t), mustJSON(t, map[string]any{"command": command}))
	if !result.IsError || !strings.Contains(result.Text, "timed out after 0.2 seconds") {
		t.Fatalf("timeout result = %+v", result)
	}
}

func TestShellToolApprovalRequestCarriesCommand(t *testing.T) {
	tool, _ := NewShellTool("bash")
	request, ok := tool.ApprovalRequest(model.ToolCall{
		ID:        "call-1",
		Name:      "bash",
		Arguments: json.RawMessage(`{"command":"echo hi"}`),
	})
	if !ok || request.Command != "echo hi" || request.ToolName != "bash" || len(request.Options) != 2 {
		t.Fatalf("request = %+v ok=%v", request, ok)
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEverySystemHasItsShell(t *testing.T) {
	for goos, want := range map[string]string{"windows": "pwsh", "darwin": "zsh", "linux": "bash"} {
		if got := ShellNameForOS(domain.HostOS(goos)); got != want {
			t.Errorf("the shell of %s is %s, want %s", goos, got, want)
		}
	}
}

func TestPythonWritesUTF8UnlessThisPCSaysOtherwise(t *testing.T) {
	name, _, _ := testShell(t)
	tool, _ := NewShellTool(name)
	show := `echo "utf8:$PYTHONUTF8"`
	if name == "pwsh" {
		show = `"utf8:$env:PYTHONUTF8"`
	}
	run := func(command string) Result {
		return executeTool(t, tool, testEnvironment(t), mustJSON(t, map[string]any{"command": command}))
	}
	t.Setenv("PYTHONUTF8", "0")
	if result := run(show); result.IsError || result.Text != "utf8:0" {
		t.Fatalf("with a value of this PC: %+v", result)
	}
	os.Unsetenv("PYTHONUTF8")
	if result := run(show); result.IsError || result.Text != "utf8:1" {
		t.Fatalf("without one: %+v", result)
	}

	python := "python3"
	if name == "pwsh" {
		python = "python"
	}
	// Windows has a python.exe that only opens the store.
	if err := exec.Command(python, "--version").Run(); err != nil {
		t.Skipf("%s does not run: %v", python, err)
	}
	// The check mark is not in code page 932, nor in 1252.
	result := run(python + ` -c "print('\u2713 \u65e5\u672c\u8a9e'); print('after')"`)
	if result.IsError || result.Text != "✓ 日本語\nafter" {
		t.Fatalf("python result = %+v", result)
	}
}

func TestShellOutputIsPlainText(t *testing.T) {
	name, _, _ := testShell(t)
	tool, _ := NewShellTool(name)
	command := `printf '\033[31mred\033[0m\n10%%\r50%%\r100%%\n'; echo "color:$NO_COLOR"`
	if name == "pwsh" {
		command = "[Console]::Write(\"`e[31mred`e[0m`n10%`r50%`r100%`n\"); \"color:$env:NO_COLOR\""
	}
	result := executeTool(t, tool, testEnvironment(t), mustJSON(t, map[string]any{"command": command}))
	if result.IsError || result.Text != "red\n100%\ncolor:1" {
		t.Fatalf("result = %+v", result)
	}
}
