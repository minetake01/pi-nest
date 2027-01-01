package hub

import (
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

// Activity is what the nodes say their sessions are doing. A session is here
// while a turn runs in it, and as long as the connection that told of it lasts.
type Activity struct {
	mu    sync.Mutex
	turns map[string]*turn
}

type turn struct {
	connection string
	// asks are the approvals the turn waits for.
	asks map[string]bool
}

func NewActivity() *Activity { return &Activity{turns: map[string]*turn{}} }

func (a *Activity) started(sessionID, connection string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.turns[sessionID] = &turn{connection: connection, asks: map[string]bool{}}
}

// settled reports whether there was a turn.
func (a *Activity) settled(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	known := a.turns[sessionID] != nil
	delete(a.turns, sessionID)
	return known
}

func (a *Activity) asked(sessionID, requestID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if turn := a.turns[sessionID]; turn != nil {
		turn.asks[requestID] = true
	}
}

// decided reports whether the turn waited for that approval.
func (a *Activity) decided(sessionID, requestID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	turn := a.turns[sessionID]
	if turn == nil || !turn.asks[requestID] {
		return false
	}
	delete(turn.asks, requestID)
	return true
}

// lost ends the turns of a connection, and reports whether there were any.
func (a *Activity) lost(connection string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	any := false
	for sessionID, turn := range a.turns {
		if turn.connection == connection {
			delete(a.turns, sessionID)
			any = true
		}
	}
	return any
}

// Idle reports whether no session has a turn running.
func (a *Activity) Idle() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.turns) == 0
}

func (a *Activity) status(sessionID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch turn := a.turns[sessionID]; {
	case turn == nil:
		return domain.SessionIdle
	case len(turn.asks) > 0:
		return domain.SessionAwaitingApproval
	default:
		return domain.SessionActive
	}
}
