package runtime

import (
	"context"
	"fmt"
	"time"
)

const (
	// packAfter is how long a session rests before its messages are compressed.
	packAfter = 30 * 24 * time.Hour
	packCheck = 10 * time.Minute
)

// packResting compresses old sessions while the node has nothing else to do.
func (r *Runtime) packResting(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(packCheck):
			r.packSessions(ctx, time.Now().Add(-packAfter))
		}
	}
}

func (r *Runtime) packSessions(ctx context.Context, since time.Time) {
	ids, err := r.sessions.Resting(since)
	if err != nil {
		r.logger(fmt.Sprintf("[node] %v", err))
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil || !r.idle() {
			return
		}
		if err := r.sessions.Pack(id); err != nil {
			r.logger(fmt.Sprintf("[node] session %s: %v", id, err))
		}
	}
}

// idle says that no session has a turn running.
func (r *Runtime) idle() bool {
	r.mu.Lock()
	sessions := make([]*liveSession, 0, len(r.live))
	for _, live := range r.live {
		sessions = append(sessions, live)
	}
	r.mu.Unlock()
	for _, live := range sessions {
		live.mu.Lock()
		running := live.running
		live.mu.Unlock()
		if running {
			return false
		}
	}
	return true
}
