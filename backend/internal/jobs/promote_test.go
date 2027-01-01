package jobs

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/liveoutput"
	"github.com/minetake01/pod-harness/backend/internal/shell"
	"github.com/minetake01/pod-harness/backend/internal/spill"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

func testShellName(t *testing.T) string {
	t.Helper()
	name := shell.For(domain.HostOS(runtime.GOOS))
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
	if _, err := registry.Stop("session-job", listed[0].ID); err != nil {
		t.Fatal(err)
	}
	stop := registry.List()[0]
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, _, status, _ := registry.Output("session-job", stop.ID, 1000)
		if strings.HasPrefix(status, string(StatusStopped)+" after ") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the job did not come to a stop")
}

func TestAPromotedCommandShowsItsOutputSoFar(t *testing.T) {
	name := testShellName(t)
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(spills)
	command := "echo listening; sleep 60"
	if name == "pwsh" {
		command = "'listening'; Start-Sleep -Seconds 60"
	}
	env := &tools.Environment{Cwd: t.TempDir(), ReadState: tools.NewReadState(), SessionID: "session-job", Spills: spills, Jobs: registry}
	result := runShell(t, env, name, command, 5)
	job := registry.List()[0]
	if _, err := registry.Stop("session-job", job.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Text, "listening") || !strings.Contains(result.Text, "background job "+job.ID) || !strings.Contains(result.Text, "do not wait or poll") {
		t.Fatalf("promotion result = %+v", result)
	}
	// The directory can be removed only once the job let go of its file.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if strings.HasPrefix(registry.List()[0].Status, string(StatusStopped)) {
			return
		}
	}
	t.Fatal("the job did not come to a stop")
}

func TestTheSessionIsToldOfAnEndItDoesNotKnow(t *testing.T) {
	name := testShellName(t)
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(spills)
	told := make(chan Ended, 4)
	registry.OnEnd = func(ended Ended) { told <- ended }
	env := &tools.Environment{Cwd: t.TempDir(), ReadState: tools.NewReadState(), SessionID: "session-job", Spills: spills, Jobs: registry}
	wait := func() Ended {
		t.Helper()
		select {
		case ended := <-told:
			return ended
		case <-time.After(20 * time.Second):
			t.Fatal("nobody was told")
			return Ended{}
		}
	}
	sleep := "sleep 60"
	failing := "sleep 2; echo broken; exit 3"
	if name == "pwsh" {
		sleep, failing = "Start-Sleep -Seconds 60", "Start-Sleep -Seconds 2; 'broken'; exit 3"
	}

	runShell(t, env, name, failing, 0.2)
	ended := wait()
	if ended.Session != "session-job" || ended.Status != StatusFailed || ended.ExitCode == nil || *ended.ExitCode != 3 ||
		// The command sleeps for 2 seconds.
		!regexp.MustCompile(`job-1 ended: failed with exit code 3 after ([2-9]|\d\d)s\.`).MatchString(ended.Text) || !strings.Contains(ended.Text, "Output:\nbroken") {
		t.Fatalf("ended = %+v", ended)
	}
	if ended.Known() {
		t.Fatal("the end is known before anyone read of it")
	}
	if _, _, _, err := registry.Output("another", ended.ID, 100); err != nil || ended.Known() {
		t.Fatalf("another session's look counts: %v", err)
	}
	if _, _, _, err := registry.Output("session-job", ended.ID, 100); err != nil || !ended.Known() {
		t.Fatalf("the session's own look does not count: %v", err)
	}

	// Its own stop is no news to a session; another's is.
	runShell(t, env, name, sleep, 0.2)
	runShell(t, env, name, sleep, 0.2)
	if _, err := registry.Stop("session-job", "job-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Stop("another", "job-3"); err != nil {
		t.Fatal(err)
	}
	if ended := wait(); ended.ID != "job-3" || ended.Status != StatusStopped {
		t.Fatalf("ended = %+v", ended)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.HasPrefix(registry.List()[1].Status, string(StatusStopped)); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("job-2 did not stop")
		}
	}
	if len(told) != 0 {
		t.Fatalf("told of its own stop: %+v", <-told)
	}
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
		text, path, status, err = registry.Output("session-job", job.ID, 10000)
		if err != nil {
			t.Fatalf("read the job's output: %v", err)
		}
		if strings.HasPrefix(status, string(StatusCompleted)+" after ") && path != "" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the job did not settle: status=%s text=%q path=%q", status, text, path)
}

func TestTheOutputOfAJobIsShownUntilItsEnd(t *testing.T) {
	name := testShellName(t)
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	pieces := make(chan liveoutput.Piece, 100)
	registry := NewRegistry(spills)
	told := make(chan Ended, 1)
	registry.OnEnd = func(ended Ended) { told <- ended }
	command := "sleep 2; echo late; sleep 2"
	if name == "pwsh" {
		command = "Start-Sleep -Seconds 2; 'late'; Start-Sleep -Seconds 2"
	}
	env := &tools.Environment{
		Cwd: t.TempDir(), ReadState: tools.NewReadState(), SessionID: "session-job", CallID: "call-1", Spills: spills, Jobs: registry,
		Output: liveoutput.New(func(piece liveoutput.Piece) { pieces <- piece }),
	}
	if result := runShell(t, env, name, command, 0.2); !strings.Contains(result.Text, "background job") {
		t.Fatalf("promotion result = %+v", result)
	}
	var text string
	for ended := false; !ended; {
		select {
		case piece := <-pieces:
			if piece.SessionID != "session-job" || piece.ToolCallID != "call-1" {
				t.Fatalf("piece = %+v", piece)
			}
			text += piece.Text
			ended = piece.Ended
		case <-time.After(20 * time.Second):
			t.Fatal("the output does not end")
		}
	}
	if text != "late\n" {
		t.Fatalf("shown %q", text)
	}
	select {
	case <-told:
	case <-time.After(20 * time.Second):
		t.Fatal("nobody was told of the end")
	}
	// The file could move, so nobody had it open.
	if _, path, _, err := registry.Output("session-job", "job-1", 100); err != nil || !strings.Contains(filepath.Base(path), "-shell-") {
		t.Fatalf("path = %q, %v", path, err)
	}
}
