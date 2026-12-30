package tools

import (
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"
	"testing"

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
