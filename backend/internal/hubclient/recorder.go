package hubclient

import (
	"context"
	"fmt"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"sync"
	"time"
)

// EventLog takes the events of a session.
type EventLog interface {
	AppendEvent(ctx context.Context, event CanonicalEvent) error
}

type Recorder struct {
	Client    EventLog
	SessionID string
	NodeID    string
	HostOS    string
	ProjectID *string
	GitHead   *string
	mu        sync.Mutex
}

func (r *Recorder) Append(ctx context.Context, actor, kind string, payload any) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	eventID, err := domain.NewUUIDv7()
	if err != nil {
		return "", err
	}
	event := CanonicalEvent{
		EventID:         eventID,
		SessionID:       r.SessionID,
		ParentSessionID: nil,
		Ts:              domain.Now(),
		Actor:           actor,
		Kind:            kind,
		Payload:         payload,
		Meta: EventMeta{
			NodeID:    r.NodeID,
			HostOS:    r.HostOS,
			ProjectID: r.ProjectID,
			GitHead:   r.GitHead,
		},
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := r.Client.AppendEvent(ctx, event); err != nil {
			lastErr = err
			apiErr, ok := err.(*APIError)
			if !ok || !apiErr.Retryable || attempt == 2 {
				return "", fmt.Errorf("append %s event: %w", kind, err)
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(1<<attempt) * 250 * time.Millisecond):
			}
			continue
		}
		return eventID, nil
	}
	return "", lastErr
}
