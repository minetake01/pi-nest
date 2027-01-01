package live

import (
	"context"
	"fmt"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

// EventLog takes the events of a session. It is the node's own record, which
// brings them to the Hub later, so a failure here is one of this PC's disk.
type EventLog interface {
	Append(ctx context.Context, event domain.Event, nodeID string) error
}

// Recorder writes what happens in one session, in order.
type Recorder struct {
	Log       EventLog
	SessionID string
	Meta      domain.EventMeta
	mu        sync.Mutex
}

// Place says where the session is from now on.
func (r *Recorder) Place(projectID, gitHead *string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Meta.ProjectID, r.Meta.GitHead = projectID, gitHead
}

func (r *Recorder) Append(ctx context.Context, actor, kind string, payload any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, err := domain.NewUUIDv7()
	if err != nil {
		return err
	}
	event := domain.Event{EventID: id, SessionID: r.SessionID, Ts: domain.Now(), Actor: actor, Kind: kind, Meta: r.Meta}
	if event.Payload, err = domain.NewPayload(kind, payload); err == nil {
		err = r.Log.Append(ctx, event, r.Meta.NodeID)
	}
	if err != nil {
		return fmt.Errorf("append %s event: %w", kind, err)
	}
	return nil
}
