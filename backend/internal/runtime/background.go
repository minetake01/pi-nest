package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/jobs"
	"github.com/minetake01/pod-harness/backend/internal/spill"
)

// openJobs needs the record to be open.
func (r *Runtime) openJobs() (err error) {
	if r.spills, err = spill.Open(filepath.Join(r.config.StateDir, "spills")); err != nil {
		return err
	}
	r.background = jobs.NewRegistry(r.spills)
	r.background.OnEnd = r.jobEnded
	r.background.OnChange = func(sessionID string) {
		r.tellJobs(sessionID, func(method string, params any) { r.record.Tell(sessionID, method, params) })
	}
	return nil
}

// tellJobs tells which jobs of a session run now.
func (r *Runtime) tellJobs(sessionID string, tell func(method string, params any)) {
	r.tellingJobs.Lock()
	defer r.tellingJobs.Unlock()
	tell("session.jobs", map[string]any{"session_id": sessionID, "jobs": r.background.Running(sessionID)})
}

func (r *Runtime) handleJobStop(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		JobID     string `json:"job_id"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if params.JobID == "" {
		return nil, domain.Invalid("params.job_id", "it is missing")
	}
	stopped, err := r.background.StopForUser(params.SessionID, params.JobID)
	if err != nil {
		return nil, fmt.Errorf("ジョブ %s を停止できません: %w", params.JobID, err)
	}
	return map[string]any{"stopped": stopped}, nil
}

// jobEnded records the end of a job and tells the session it belongs to.
func (r *Runtime) jobEnded(ended jobs.Ended) {
	session, err := r.live.Get(ended.Session)
	if err != nil {
		r.logger(fmt.Sprintf("[jobs] %s: %v", ended.ID, err))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := session.Record(ctx, domain.ActorSystem, "job_ended", domain.JobEndedPayload{
		JobID: ended.ID, Command: ended.Command, Status: string(ended.Status), ExitCode: ended.ExitCode, Text: ended.Text,
	}); err != nil {
		// The model still needs to know.
		r.logger(fmt.Sprintf("[jobs] record the end of %s: %v", ended.ID, err))
	}
	r.live.JobEnded(session, ended)
}
