// Package jobs answers for the shell commands that outlived their calls: a
// command whose call gave up on it keeps running in the background, its
// output keeps arriving, and the model can look in on it or stop it.
package jobs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/proc"
	"github.com/minetake01/pod-harness/backend/internal/spill"
	"github.com/minetake01/pod-harness/backend/internal/termtext"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// Status is where a job stands.
type Status string

const (
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusStopped   Status = "stopped"
)

// Job is one command running, or finished, in the background.
type Job struct {
	ID      string
	Session string
	// Call is the tool call that started the command.
	Call    string
	Command string
	// Since is when the command moved to the background.
	Since time.Time
	// started is when the command itself began.
	started time.Time
	cmd     *exec.Cmd

	mu         sync.Mutex
	outputPath string
	status     Status
	exitCode   *int
	// took is how long the command ran in all, once it has ended.
	took time.Duration
	// stopped records that the registry itself ended the command: the wait
	// then reports a kill, but the cause was the stop.
	stopped bool
	// byUser says that a person stopped it, not an agent.
	byUser bool
	// known says that the session the job belongs to has seen the end, or
	// caused it, and need not be told.
	known bool
}

// endedOutput is how much of a job's output the news of its end carries.
const endedOutput = 4000

// Ended is the news that a job came to its end.
type Ended struct {
	ID       string
	Session  string
	Command  string
	Status   Status
	ExitCode *int
	// ByUser says that a person stopped the job.
	ByUser bool
	// Text is what the model reads.
	Text string
	job  *Job
}

// Known says whether the session has learned of the end in another way since.
func (e Ended) Known() bool {
	e.job.mu.Lock()
	defer e.job.mu.Unlock()
	return e.job.known
}

func (j *Job) ended() Ended {
	output, path, status, err := j.Text(endedOutput)
	command, _, more := strings.Cut(strings.TrimSpace(j.Command), "\n")
	if runes := []rune(command); len(runes) > 200 {
		command, more = string(runes[:200]), true
	}
	if more {
		command += "…"
	}
	text := fmt.Sprintf("Background job %s ended: %s.\nCommand: %s\n", j.ID, j.standing(), command)
	j.mu.Lock()
	byUser := j.byUser && status == StatusStopped
	j.mu.Unlock()
	if byUser {
		text += "Do not start it again unless the user asks for it.\n"
	}
	output = strings.TrimRight(output, "\r\n")
	switch {
	case err != nil:
		text += fmt.Sprintf("Its output is not available: %v", err)
	case output == "":
		text += "It wrote no output."
	default:
		text += "Output:\n" + output
		if info, statErr := os.Stat(path); statErr == nil && info.Size() > endedOutput {
			text += fmt.Sprintf("\n\n[Only the end of the output is shown. Full output: %s]", path)
		}
	}
	return Ended{ID: j.ID, Session: j.Session, Command: j.Command, Status: status, ExitCode: j.exitCode, ByUser: byUser, Text: text, job: j}
}

// Text returns the last bytes of the job's output as plain text, where the whole
// of it is kept, and where it stands.
func (j *Job) Text(tail int64) (string, string, Status, error) {
	j.mu.Lock()
	outputPath, status := j.outputPath, j.status
	j.mu.Unlock()
	file, err := os.Open(outputPath)
	if err != nil {
		return "", "", status, fmt.Errorf("read the job's output: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", "", status, fmt.Errorf("size the job's output: %w", err)
	}
	text, err := termtext.ReadTail(file, info.Size(), tail)
	if err != nil {
		return "", "", status, fmt.Errorf("read the job's output: %w", err)
	}
	return text, outputPath, status, nil
}

// Registry owns the jobs of one node.
type Registry struct {
	// OnEnd hears of every job that ended without its session knowing. It is
	// set before the first job.
	OnEnd func(Ended)
	// OnChange hears of every session whose running jobs are others than before.
	// It is set before the first job, too.
	OnChange func(sessionID string)
	spills   *spill.Store
	mu       sync.Mutex
	jobs     map[string]*Job
	seq      int
}

// Running is a job that still runs, as people are shown it.
type Running struct {
	ID         string    `json:"id"`
	ToolCallID string    `json:"tool_call_id"`
	Command    string    `json:"command"`
	Since      time.Time `json:"since"`
}

// NewRegistry prepares a node's job registry.
func NewRegistry(spills *spill.Store) *Registry {
	return &Registry{spills: spills, jobs: map[string]*Job{}}
}

// Promote adopts a command its call gave up on. The command keeps running and
// its output keeps going to the file it already writes to; when it ends, the
// file moves into the session's spill store. It names the job it became.
// done is the caller's wait for the command: the caller started it, so the
// job listens to that wait instead of starting a second one. unwatch is called
// before the file moves, which Windows refuses while somebody reads it.
func (r *Registry) Promote(sessionID, callID, command string, started time.Time, outputPath string, cmd *exec.Cmd, done <-chan error, unwatch func()) (string, error) {
	if r == nil {
		return "", fmt.Errorf("the node keeps no background jobs")
	}
	if cmd == nil || cmd.Process == nil {
		return "", fmt.Errorf("the command is not running")
	}
	if done == nil {
		return "", fmt.Errorf("the caller's wait for the command is required")
	}
	r.mu.Lock()
	r.seq++
	job := &Job{
		ID:         fmt.Sprintf("job-%d", r.seq),
		Session:    sessionID,
		Call:       callID,
		Command:    command,
		Since:      time.Now().UTC(),
		started:    started,
		cmd:        cmd,
		outputPath: outputPath,
		status:     StatusRunning,
	}
	r.jobs[job.ID] = job
	spills := r.spills
	r.mu.Unlock()
	go func() {
		waitErr := <-done
		took := time.Since(started)
		unwatch()
		job.mu.Lock()
		job.took = took
		switch {
		case waitErr == nil:
			job.status = StatusCompleted
		case job.stopped:
			job.status = StatusStopped
		default:
			job.status = StatusFailed
			var exit *exec.ExitError
			if errors.As(waitErr, &exit) {
				code := exit.ExitCode()
				job.exitCode = &code
			}
		}
		if spills != nil {
			if adopted, adoptErr := spills.Adopt(job.outputPath, job.Session); adoptErr == nil {
				job.outputPath = adopted
			}
		}
		known := job.known
		job.mu.Unlock()
		r.changed(sessionID)
		if r.OnEnd != nil && !known {
			r.OnEnd(job.ended())
		}
	}()
	r.changed(sessionID)
	return job.ID, nil
}

func (r *Registry) changed(sessionID string) {
	if r.OnChange != nil {
		r.OnChange(sessionID)
	}
}

// Running says which jobs of a session still run, oldest first.
func (r *Registry) Running(sessionID string) []Running {
	r.mu.Lock()
	defer r.mu.Unlock()
	running := []Running{}
	for seq := 1; seq <= r.seq; seq++ {
		job, ok := r.jobs[fmt.Sprintf("job-%d", seq)]
		if ok && job.Session == sessionID && job.ReadStatus() == StatusRunning {
			running = append(running, Running{ID: job.ID, ToolCallID: job.Call, Command: job.Command, Since: job.Since})
		}
	}
	return running
}

// List says what the registry keeps, oldest first.
func (r *Registry) List() []tools.JobView {
	r.mu.Lock()
	defer r.mu.Unlock()
	ordered := make([]tools.JobView, 0, len(r.jobs))
	for seq := 1; seq <= r.seq; seq++ {
		if job, ok := r.jobs[fmt.Sprintf("job-%d", seq)]; ok {
			ordered = append(ordered, tools.JobView{ID: job.ID, Command: job.Command, Status: job.standing()})
		}
	}
	return ordered
}

// Output reads the end of a job's output for a session.
func (r *Registry) Output(sessionID, id string, tail int64) (string, string, string, error) {
	r.mu.Lock()
	job, ok := r.jobs[id]
	r.mu.Unlock()
	if !ok {
		return "", "", "", unknownJob(id)
	}
	// Where it stands comes first: an end that falls between the two is still
	// news, while the other order would call half an output complete.
	over, standing := job.ReadStatus() != StatusRunning, job.standing()
	text, path, _, err := job.Text(tail)
	if err == nil && over && sessionID == job.Session {
		job.mu.Lock()
		job.known = true
		job.mu.Unlock()
	}
	return text, path, standing, err
}

// Stop ends a job and everything it left running, on behalf of a session. It
// says whether the job was still running.
func (r *Registry) Stop(sessionID, id string) (bool, error) {
	r.mu.Lock()
	job, ok := r.jobs[id]
	r.mu.Unlock()
	if !ok {
		return false, unknownJob(id)
	}
	return job.stop(sessionID == job.Session, false)
}

// StopForUser ends a job of a session because a person said so, which the session
// is told. It says whether there was such a job that still ran.
func (r *Registry) StopForUser(sessionID, id string) (bool, error) {
	r.mu.Lock()
	job, ok := r.jobs[id]
	r.mu.Unlock()
	if !ok || job.Session != sessionID {
		return false, nil
	}
	return job.stop(false, true)
}

func (j *Job) stop(known, byUser bool) (bool, error) {
	j.mu.Lock()
	if j.status != StatusRunning {
		j.mu.Unlock()
		return false, nil
	}
	// The stop decided the cause: the wait's report of the kill stands down.
	j.stopped, j.known, j.byUser = true, known, byUser
	j.mu.Unlock()
	if err := proc.KillTree(j.cmd); err != nil {
		j.mu.Lock()
		j.stopped, j.known, j.byUser = false, false, false
		j.mu.Unlock()
		if errors.Is(err, os.ErrProcessDone) {
			// It came to its end by itself in the meantime.
			return false, nil
		}
		return true, err
	}
	return true, nil
}

// StopAll ends every job still running. The node calls it when it stops: the
// jobs are its children, and a process left running with no one to read it
// is an orphan. Nobody is told of these ends.
func (r *Registry) StopAll() {
	r.mu.Lock()
	all := make([]*Job, 0, len(r.jobs))
	for _, job := range r.jobs {
		all = append(all, job)
	}
	r.mu.Unlock()
	for _, job := range all {
		_, _ = r.Stop(job.Session, job.ID)
	}
}

// ReadStatus says where the job stands.
func (j *Job) ReadStatus() Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status
}

// standing is the status in words, with the exit code of a command that failed
// and the time that an ended one took. A session that reads of the end here gets
// no news of it, so the time has to be in both.
func (j *Job) standing() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.status == StatusRunning {
		return string(j.status)
	}
	standing := string(j.status)
	if j.exitCode != nil {
		standing += fmt.Sprintf(" with exit code %d", *j.exitCode)
	} else if j.byUser && j.status == StatusStopped {
		standing += " by the user"
	}
	return standing + " after " + tools.Took(j.took)
}

func unknownJob(id string) error {
	return fmt.Errorf("There is no background job %s. Use list to see the ids; jobs do not survive a restart of Pod Harness.", id)
}
