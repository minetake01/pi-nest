package live

import (
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// Ask is a question to a person that a turn waits for.
type Ask struct {
	SessionID, RequestID string
	// Shown is what the person is shown, signed.
	Shown  trust.Signed
	answer chan approval.Result
}

// Answer delivers the one answer.
func (a *Ask) Answer() <-chan approval.Result { return a.answer }

func (a *Ask) decide(result approval.Result) {
	select {
	case a.answer <- result:
	default:
		// It has its answer.
	}
}

// Asks are the questions that wait in all sessions.
type Asks struct {
	mu      sync.Mutex
	waiting map[*Ask]bool
}

// Ask puts a question. It waits until done is called.
func (a *Asks) Ask(sessionID, requestID string, shown trust.Signed) (ask *Ask, done func()) {
	ask = &Ask{SessionID: sessionID, RequestID: requestID, Shown: shown, answer: make(chan approval.Result, 1)}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.waiting == nil {
		a.waiting = map[*Ask]bool{}
	}
	a.waiting[ask] = true
	return ask, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.waiting, ask)
	}
}

// Waiting lists those of a session, or all with an empty id.
func (a *Asks) Waiting(sessionID string) []*Ask {
	a.mu.Lock()
	defer a.mu.Unlock()
	waiting := []*Ask{}
	for ask := range a.waiting {
		if sessionID == "" || sessionID == ask.SessionID {
			waiting = append(waiting, ask)
		}
	}
	return waiting
}

// AllowAll answers everything that waits, when nothing is asked any more.
func (a *Asks) AllowAll() {
	for _, ask := range a.Waiting("") {
		ask.decide(approval.AllowedAll)
	}
}

// Decide takes a person's decision only on the question they saw, which digest
// names: ids can repeat.
func (a *Asks) Decide(sessionID, requestID, digest string, decision approval.Decision) bool {
	if decision != approval.DecisionAllowOnce && decision != approval.DecisionRejectOnce {
		return false
	}
	for _, ask := range a.Waiting(sessionID) {
		if ask.RequestID == requestID && ask.Shown.Digest() == digest {
			ask.decide(approval.Result{Decision: decision, DecidedBy: "user"})
			return true
		}
	}
	return false
}
