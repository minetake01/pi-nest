package runtime

import (
	"context"
	"fmt"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/jobs"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

// notTheUser opens a text that rides as a user message although the user did
// not say it: the model reads whose words it is looking at.
const notTheUser = "Added automatically by PiNest, not written by the user:\n"

// begin claims the session for one turn. It says false while another runs. The
// caller holds live.mu.
func (live *liveSession) begin() (context.Context, bool) {
	if live.running {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	live.running, live.steerable, live.cancel = true, true, cancel
	return ctx, true
}

// end releases the session. well says that the turn was neither stopped nor
// failed. What jobs reported stays: the next turn reads it.
func (live *liveSession) end(well bool) {
	live.mu.Lock()
	defer live.mu.Unlock()
	live.cancel()
	live.running, live.steerable, live.woken, live.cancel = false, false, false, nil
	live.steer, live.supplements = nil, nil
	live.quiet = !well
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

// takeSupplements hands over what the next model call reads besides what the
// user said.
func (live *liveSession) takeSupplements() []string {
	live.mu.Lock()
	defer live.mu.Unlock()
	texts := live.supplements
	for _, ended := range live.news() {
		texts = append(texts, notTheUser+ended.Text)
	}
	if live.woken && len(texts) > 0 {
		texts[len(texts)-1] += "\n\nThe user has not sent a new message. Continue the work that was waiting for this. If none was, only tell the user briefly how it ended."
	}
	live.supplements, live.ended, live.woken = nil, nil, false
	return texts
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
	if _, err := live.recorder.Append(ctx, hubclient.ActorSystem, "job_ended", hubclient.JobEndedPayload{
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
// a turn that the user stopped or that failed, the news waits for the user.
func (r *Runtime) wake(live *liveSession) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.quiet || len(live.news()) == 0 {
		return
	}
	ctx, ok := live.begin()
	if !ok {
		return
	}
	live.woken = true
	go func() {
		sessionID := live.session.SessionID
		r.notify("session.turn_started", map[string]any{"session_id": sessionID})
		stop, err := r.resume(ctx, live)
		if err != nil {
			r.logger(fmt.Sprintf("[jobs] continue session %s: %v", sessionID, err))
		}
		live.end(err == nil && stop != model.StopCancelled)
		r.notifyTurnSettled(sessionID, stop, err)
		r.wake(live)
	}()
}

func (r *Runtime) resume(ctx context.Context, live *liveSession) (model.StopReason, error) {
	monitor, err := r.startMonitor(live, "")
	if err != nil {
		return "", err
	}
	if monitor != nil {
		defer monitor.Close()
	}
	agentInstance, err := r.newAgent(live)
	if err != nil {
		return "", err
	}
	return agentInstance.Resume(ctx, live.session)
}
