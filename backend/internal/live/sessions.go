// Package live runs the sessions of a node that are in use: one turn at a time in
// each, with what is said, told and asked in the meantime.
package live

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/jobs"
	"github.com/minetake01/pod-harness/backend/internal/model"
)

// Work is what a turn does. The session is locked for others until it returns.
type Work func(ctx context.Context) (model.StopReason, error)

type Options struct {
	// Load takes a stored session into use.
	Load func(id string) (*Session, error)
	// Resume is the turn that nobody asked for: a job ended, and the model reads of
	// it.
	Resume func(ctx context.Context, session *Session) (model.StopReason, error)
	// Started and Settled hear of every turn, in order. asked says that somebody
	// waits for its result. They must not come back to the session.
	Started func(sessionID string)
	Settled func(sessionID string, asked bool, stop model.StopReason, err error)
}

type Sessions struct {
	Asks
	options Options
	turns   sync.WaitGroup

	mu    sync.Mutex
	inUse map[string]*Session
}

func New(options Options) *Sessions {
	return &Sessions{options: options, inUse: map[string]*Session{}}
}

func (s *Sessions) Get(id string) (*Session, error) {
	if session := s.used(id); session != nil {
		return session, nil
	}
	session, err := s.options.Load(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if first := s.inUse[id]; first != nil {
		return first, nil
	}
	s.inUse[id] = session
	return session, nil
}

func (s *Sessions) used(id string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inUse[id]
}

func (s *Sessions) all() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessions := make([]*Session, 0, len(s.inUse))
	for _, session := range s.inUse {
		sessions = append(sessions, session)
	}
	return sessions
}

// Turn does the work as the one turn of the session, for somebody who waits for
// it.
func (s *Sessions) Turn(session *Session, work Work) (model.StopReason, error) {
	session.mu.Lock()
	ctx, ok := s.begin(session)
	session.mu.Unlock()
	if !ok {
		return "", errors.New("このセッションでは、すでにターンが動いています")
	}
	stop, err := work(ctx)
	s.end(session, true, stop, err)
	s.wake(session)
	return stop, err
}

// begin claims the session for one turn. It says false while another runs. The
// caller holds session.mu.
func (s *Sessions) begin(session *Session) (context.Context, bool) {
	if session.running {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	session.running, session.steerable, session.cancel = true, true, cancel
	session.seen = *session.session
	s.turns.Add(1)
	s.options.Started(session.ID)
	return ctx, true
}

// end releases the session. What jobs reported stays: the next turn reads it.
func (s *Sessions) end(session *Session, asked bool, stop model.StopReason, err error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	defer s.turns.Done()
	session.cancel()
	session.running, session.steerable, session.woken, session.cancel = false, false, false, nil
	session.steer, session.supplements = nil, nil
	if session.monitor != nil {
		session.monitor.Close()
		session.monitor = nil
	}
	session.quiet = err != nil || stop == model.StopCancelled
	// Under the lock, so that it is told before the next turn begins.
	s.options.Settled(session.ID, asked, stop, err)
}

// JobEnded lets the model read that a job of the session ended.
func (s *Sessions) JobEnded(session *Session, ended jobs.Ended) {
	session.mu.Lock()
	session.ended = append(session.ended, ended)
	session.mu.Unlock()
	s.wake(session)
}

// wake starts a turn when a job ended and no turn is there to read of it. After
// a turn that the user stopped or that failed, the news waits for the user, and so
// does a job that the user stopped.
func (s *Sessions) wake(session *Session) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.quiet || !session.newsToAnswer() {
		return
	}
	ctx, ok := s.begin(session)
	if !ok {
		return
	}
	session.woken = true
	go func() {
		stop, err := s.options.Resume(ctx, session)
		s.end(session, false, stop, err)
		s.wake(session)
	}()
}

// Running tells of the sessions with a turn. An empty id means all of them. The
// end of a turn is told after it.
func (s *Sessions) Running(id string, tell func(id string)) {
	for _, session := range s.all() {
		if id != "" && id != session.ID {
			continue
		}
		session.mu.Lock()
		if session.running {
			tell(session.ID)
		}
		session.mu.Unlock()
	}
}

// Idle says that no session has a turn running.
func (s *Sessions) Idle() bool {
	idle := true
	s.Running("", func(string) { idle = false })
	return idle
}

// Status is what the session is doing now.
func (s *Sessions) Status(id string) string {
	if len(s.Waiting(id)) > 0 {
		return domain.SessionAwaitingApproval
	}
	status := domain.SessionIdle
	if session := s.used(id); session != nil {
		session.mu.Lock()
		defer session.mu.Unlock()
		if session.running {
			status = domain.SessionActive
		}
	}
	return status
}

// Stop cancels every turn and gives them a moment to end.
func (s *Sessions) Stop() {
	for _, session := range s.all() {
		session.Cancel()
	}
	ended := make(chan struct{})
	go func() { s.turns.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
	}
}
