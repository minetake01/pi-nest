package runtime

import (
	"context"
	"fmt"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

// eventLog takes the events of a session. It is the node's own record, which
// brings them to the Hub later, so a failure here is one of this PC's disk.
type eventLog interface {
	Append(ctx context.Context, event domain.Event, nodeID string) error
}

// recorder writes what happens in one session, in order.
type recorder struct {
	log       eventLog
	sessionID string
	meta      domain.EventMeta
	mu        sync.Mutex
}

func (r *recorder) append(ctx context.Context, actor, kind string, payload any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, err := domain.NewUUIDv7()
	if err != nil {
		return err
	}
	event := domain.Event{EventID: id, SessionID: r.sessionID, Ts: domain.Now(), Actor: actor, Kind: kind, Meta: r.meta}
	if event.Payload, err = domain.NewPayload(kind, payload); err == nil {
		err = r.log.Append(ctx, event, r.meta.NodeID)
	}
	if err != nil {
		return fmt.Errorf("append %s event: %w", kind, err)
	}
	return nil
}
