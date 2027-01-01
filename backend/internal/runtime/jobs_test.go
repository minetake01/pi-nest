package runtime

import (
	"encoding/json"
	"os/exec"
	goruntime "runtime"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/shell"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// A command that writes nothing is the one that most needs to be seen.
func TestTheRunningJobsOfASessionAreShownAndCanBeStopped(t *testing.T) {
	name, command := shell.For(domain.HostOS(goruntime.GOOS)), "sleep 60"
	if name == "pwsh" {
		command = "Start-Sleep -Seconds 60"
	}
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
	s := serveNode(t)
	told := func(ui *screen, count int) []any {
		t.Helper()
		var jobs []any
		ui.next(func(message map[string]any) bool {
			if message["method"] != "session.jobs" {
				return false
			}
			params := message["params"].(map[string]any)
			jobs = params["jobs"].([]any)
			return params["session_id"] == s.session && len(jobs) == count
		})
		return jobs
	}
	first := s.connect()
	first.call("sessions.subscribe", map[string]any{"session_id": s.session})

	shell, err := tools.NewShellTool(name)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 0.2})
	env := &tools.Environment{Cwd: t.TempDir(), SessionID: s.session, CallID: "call-1", Spills: s.rt.spills, Jobs: s.rt.background, Output: s.rt.output}
	if result, err := shell.Execute(t.Context(), args, env); err != nil || result.IsError {
		t.Fatalf("result = %+v, %v", result, err)
	}
	second := s.connect()
	second.call("sessions.subscribe", map[string]any{"session_id": s.session})
	for _, ui := range []*screen{first, second} {
		job := told(ui, 1)[0].(map[string]any)
		if job["id"] != "job-1" || job["tool_call_id"] != "call-1" || job["command"] != command || job["since"] == "" {
			t.Fatalf("job = %v", job)
		}
	}

	stop := func(id string) any {
		t.Helper()
		result, err := first.instruct("jobs.stop", map[string]any{"session_id": s.session, "job_id": id})()
		if err != nil {
			t.Fatal(err)
		}
		return result["stopped"]
	}
	if stop("job-9") != false {
		t.Fatal("stopped a job that is not there")
	}
	if stop("job-1") != true {
		t.Fatal("the job did not run any more")
	}
	for _, ui := range []*screen{first, second} {
		told(ui, 0)
	}
	if stop("job-1") != false {
		t.Fatal("stopped twice")
	}
}

func TestAJobOfAnotherSessionIsNotStopped(t *testing.T) {
	s := serveNode(t)
	name, command := shell.For(domain.HostOS(goruntime.GOOS)), "sleep 60"
	if name == "pwsh" {
		command = "Start-Sleep -Seconds 60"
	}
	shell, err := tools.NewShellTool(name)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 0.2})
	env := &tools.Environment{Cwd: t.TempDir(), SessionID: "another", Spills: s.rt.spills, Jobs: s.rt.background}
	if result, err := shell.Execute(t.Context(), args, env); err != nil || result.IsError {
		t.Skipf("no job began: %+v, %v", result, err)
	}
	defer s.rt.background.Stop("another", "job-1")
	if stopped, err := s.rt.background.StopForUser(s.session, "job-1"); stopped || err != nil {
		t.Fatalf("stopped = %v, %v", stopped, err)
	}
	if running := s.rt.background.Running("another"); len(running) != 1 {
		t.Fatalf("running = %v", running)
	}
	if running := s.rt.background.Running(s.session); len(running) != 0 {
		t.Fatalf("shown in the wrong session: %v", running)
	}
}
