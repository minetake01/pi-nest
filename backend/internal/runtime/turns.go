package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/jobs"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/spill"
)

// notTheUser opens a text that rides as a user message although the user did
// not say it: the model reads whose words it is looking at.
const notTheUser = "Added automatically by PiNest, not written by the user:\n"

// begin claims the session for one turn. It says false while another runs. The
// caller holds live.mu.
func (r *Runtime) begin(live *liveSession) (context.Context, bool) {
	if live.running {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	live.running, live.steerable, live.cancel = true, true, cancel
	live.seen = *live.session
	r.turns.Add(1)
	r.tellHub("session.turn_started", map[string]any{"session_id": live.session.SessionID})
	r.record.SessionsChanged()
	return ctx, true
}

// end releases the session. What jobs reported stays: the next turn reads it.
// asked says that a GUI waits for the answer to its prompt.
func (r *Runtime) end(live *liveSession, asked bool, stop model.StopReason, err error) {
	live.mu.Lock()
	defer live.mu.Unlock()
	defer r.turns.Done()
	live.cancel()
	live.running, live.steerable, live.woken, live.cancel = false, false, false, nil
	live.steer, live.supplements = nil, nil
	if live.monitor != nil {
		live.monitor.Close()
		live.monitor = nil
	}
	live.quiet = err != nil || stop == model.StopCancelled
	params := map[string]any{"session_id": live.session.SessionID}
	if err != nil {
		params["error"] = err.Error()
	} else {
		params["stop_reason"] = string(stop)
	}
	// Under the lock, so that it is told before the next turn begins.
	r.tellHub("session.turn_settled", params)
	if !asked {
		r.record.Tell(live.session.SessionID, "session.turn_settled", params)
	}
	r.record.SessionsChanged()
}

// view is the session as others may read it at any time.
func (live *liveSession) view() *agent.Session {
	live.mu.Lock()
	defer live.mu.Unlock()
	view := live.seen
	if !live.running {
		view = *live.session
	}
	return &view
}

// news drops what the session has learned by itself and returns the rest. The
// caller holds live.mu.
func (live *liveSession) news() []jobs.Ended {
	unknown := live.ended[:0]
	for _, ended := range live.ended {
		if !ended.Known() {
			unknown = append(unknown, ended)
		}
	}
	live.ended = unknown
	return unknown
}

// newsToAnswer says whether the model has to go on because of the news. A job that
// the user stopped is no reason: the model reads of it when it goes on anyway. The
// caller holds live.mu.
func (live *liveSession) newsToAnswer() bool {
	return slices.ContainsFunc(live.news(), func(ended jobs.Ended) bool { return !ended.ByUser })
}

// takeSupplements hands over what the next model call reads besides what the
// user said.
func (live *liveSession) takeSupplements() []agent.Supplement {
	live.mu.Lock()
	defer live.mu.Unlock()
	added := live.supplements
	for _, ended := range live.news() {
		added = append(added, agent.Supplement{Origin: model.OriginJob, Text: notTheUser + ended.Text})
	}
	if live.woken && len(added) > 0 {
		added[len(added)-1].Text += "\n\nThe user has not sent a new message. Continue the work that was waiting for this. If none was, only tell the user briefly how it ended."
	}
	live.supplements, live.ended, live.woken = nil, nil, false
	return added
}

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
	live, err := r.liveSession(ended.Session)
	if err != nil {
		r.logger(fmt.Sprintf("[jobs] %s: %v", ended.ID, err))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := live.recorder.append(ctx, domain.ActorSystem, "job_ended", domain.JobEndedPayload{
		JobID: ended.ID, Command: ended.Command, Status: string(ended.Status), ExitCode: ended.ExitCode, Text: ended.Text,
	}); err != nil {
		// The model still needs to know.
		r.logger(fmt.Sprintf("[jobs] record the end of %s: %v", ended.ID, err))
	}
	live.mu.Lock()
	live.ended = append(live.ended, ended)
	live.mu.Unlock()
	r.wake(live)
}

// wake starts a turn when a job ended and no turn is there to read of it. After
// a turn that the user stopped or that failed, the news waits for the user, and so
// does a job that the user stopped.
func (r *Runtime) wake(live *liveSession) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.quiet || !live.newsToAnswer() {
		return
	}
	ctx, ok := r.begin(live)
	if !ok {
		return
	}
	live.woken = true
	go func() {
		stop, err := r.resume(ctx, live)
		if err != nil {
			r.logger(fmt.Sprintf("[jobs] continue session %s: %v", live.session.SessionID, err))
		}
		r.end(live, false, stop, err)
		r.wake(live)
	}()
}

func (r *Runtime) resume(ctx context.Context, live *liveSession) (model.StopReason, error) {
	if err := r.startMonitor(live, ""); err != nil {
		return "", err
	}
	agentInstance, err := r.newAgent(live)
	if err != nil {
		return "", err
	}
	return agentInstance.Resume(ctx, live.session)
}

// sessionStatus is what the session is doing now.
func (r *Runtime) sessionStatus(sessionID string) string {
	r.mu.Lock()
	live := r.live[sessionID]
	asking := false
	for _, pending := range r.pending {
		asking = asking || pending.sessionID == sessionID
	}
	r.mu.Unlock()
	if asking {
		return domain.SessionAwaitingApproval
	}
	if live != nil {
		live.mu.Lock()
		defer live.mu.Unlock()
		if live.running {
			return domain.SessionActive
		}
	}
	return domain.SessionIdle
}
