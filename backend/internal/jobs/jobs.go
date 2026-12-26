// Package jobs answers for the shell commands that outlived their calls: a
// command whose call gave up on it keeps running in the background, its
// output keeps arriving, and the model can look in on it or stop it.
package jobs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/proc"
	"github.com/minetake01/pi-nest/backend/internal/spill"
	"github.com/minetake01/pi-nest/backend/internal/tools"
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
	Command string
	cmd     *exec.Cmd

	mu         sync.Mutex
	outputPath string
	status     Status
	exitCode   *int
	// stopped records that the registry itself ended the command: the wait
	// then reports a kill, but the cause was the stop.
	stopped bool
}

// Text returns the last bytes of the job's output, where the whole of it is
// kept, and where it stands.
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
	readFrom := info.Size() - tail
	if readFrom < 0 {
		readFrom = 0
	}
	data := make([]byte, info.Size()-readFrom)
	if _, err := file.ReadAt(data, readFrom); err != nil && err != io.EOF {
		return "", "", status, fmt.Errorf("read the job's output: %w", err)
	}
	return string(data), outputPath, status, nil
}

// Registry owns the jobs of one node.
type Registry struct {
	spills *spill.Store
	mu     sync.Mutex
	jobs   map[string]*Job
	seq    int
}

// NewRegistry prepares a node's job registry.
func NewRegistry(spills *spill.Store) *Registry {
	return &Registry{spills: spills, jobs: map[string]*Job{}}
}

// Promote adopts a command its call gave up on. The command keeps running and
// its output keeps going to the file it already writes to; when it ends, the
// file moves into the session's spill store. It names the job it became.
// done is the caller's wait for the command: the caller started it, so the
// job listens to that wait instead of starting a second one.
func (r *Registry) Promote(sessionID, command, outputPath string, cmd *exec.Cmd, done <-chan error) (string, error) {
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
		Command:    command,
		cmd:        cmd,
		outputPath: outputPath,
		status:     StatusRunning,
	}
	r.jobs[job.ID] = job
	spills := r.spills
	r.mu.Unlock()
	go func() {
		waitErr := <-done
		job.mu.Lock()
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
			if adopted, adoptErr := spills.Adopt(job.outputPath, job.Session, "job-output"); adoptErr == nil {
				job.outputPath = adopted
			}
		}
		job.mu.Unlock()
	}()
	return job.ID, nil
}

// List says what the registry keeps, oldest first.
func (r *Registry) List() []tools.JobView {
	r.mu.Lock()
	defer r.mu.Unlock()
	ordered := make([]tools.JobView, 0, len(r.jobs))
	for seq := 1; seq <= r.seq; seq++ {
		if job, ok := r.jobs[fmt.Sprintf("job-%d", seq)]; ok {
			ordered = append(ordered, tools.JobView{ID: job.ID, Command: job.Command, Status: string(job.readStatus())})
		}
	}
	return ordered
}

// Output reads the end of a job's output.
func (r *Registry) Output(id string, tail int64) (string, string, string, error) {
	r.mu.Lock()
	job, ok := r.jobs[id]
	r.mu.Unlock()
	if !ok {
		return "", "", "", fmt.Errorf("no background job %s", id)
	}
	text, path, status, err := job.Text(tail)
	return text, path, string(status), err
}

// Stop ends a job and everything it left running. It says whether the job was
// still running.
func (r *Registry) Stop(id string) (bool, error) {
	r.mu.Lock()
	job, ok := r.jobs[id]
	r.mu.Unlock()
	if !ok {
		return false, fmt.Errorf("no background job %s", id)
	}
	job.mu.Lock()
	cmd, status := job.cmd, job.status
	job.mu.Unlock()
	if status != StatusRunning {
		return false, nil
	}
	// The stop decided the cause: the wait's report of the kill stands down.
	job.stopped = true
	if err := proc.KillTree(cmd); err != nil {
		return true, err
	}
	return true, nil
}

// StopAll ends every job still running. The node calls it when it stops: the
// jobs are its children, and a process left running with no one to read it
// is an orphan.
func (r *Registry) StopAll() {
	for _, job := range r.List() {
		_, _ = r.Stop(job.ID)
	}
}

// ReadStatus says where the job stands.
func (j *Job) ReadStatus() Status {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.status
}

func (j *Job) readStatus() Status {
	return j.ReadStatus()
}
