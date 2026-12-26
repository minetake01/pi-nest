package jobs

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/spill"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

func testShellName(t *testing.T) string {
	t.Helper()
	name := tools.ShellNameForOS(runtime.GOOS)
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
	return name
}

func runShell(t *testing.T, env *tools.Environment, name, command string, timeout float64) tools.Result {
	t.Helper()
	tool, err := tools.NewShellTool(name)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"command": command, "timeout": timeout})
	if err != nil {
		t.Fatal(err)
	}
	result, executeErr := tool.Execute(t.Context(), data, env)
	if executeErr != nil {
		t.Fatalf("shell Execute: %v", executeErr)
	}
	return result
}

func TestShellPromotesATimedOutCommandToAJob(t *testing.T) {
	name := testShellName(t)
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(spills)
	command := "sleep 5"
	if name == "pwsh" {
		command = "Start-Sleep -Seconds 5"
	}
	env := &tools.Environment{Cwd: t.TempDir(), ReadState: tools.NewReadState(), SessionID: "session-job", Spills: spills, Jobs: registry}
	result := runShell(t, env, name, command, 0.2)
	if result.IsError {
		t.Fatalf("a promoted command is not a failure: %+v", result)
	}
	if !strings.Contains(result.Text, "background job") {
		t.Fatalf("promotion result = %+v", result)
	}
	listed := registry.List()
	if len(listed) != 1 || listed[0].Status != "running" {
		t.Fatalf("the registry shows %+v, want one running job", listed)
	}
	if _, err := registry.Stop(listed[0].ID); err != nil {
		t.Fatal(err)
	}
	stop := registry.List()[0]
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, _, status, _ := registry.Output(stop.ID, 1000)
		if status == string(StatusStopped) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the job did not come to a stop")
}

func TestAFinishedJobKeepsItsWholeOutput(t *testing.T) {
	name := testShellName(t)
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(spills)
	command := "sleep 0.2"
	if name == "pwsh" {
		command = "Start-Sleep -Milliseconds 200"
	}
	env := &tools.Environment{Cwd: t.TempDir(), ReadState: tools.NewReadState(), SessionID: "session-job", Spills: spills, Jobs: registry}
	result := runShell(t, env, name, command, 0.1)
	if !strings.Contains(result.Text, "background job") {
		t.Fatalf("promotion result = %+v", result)
	}
	job := registry.List()[0]
	deadline := time.Now().Add(10 * time.Second)
	var text, path, status string
	for time.Now().Before(deadline) {
		text, path, status, err = registry.Output(job.ID, 10000)
		if err != nil {
			t.Fatalf("read the job's output: %v", err)
		}
		if status == string(StatusCompleted) && path != "" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the job did not settle: status=%s text=%q path=%q", status, text, path)
}
