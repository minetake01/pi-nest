// Package record keeps what was said and done in sessions, and shows it. A node
// has the record of its own sessions, the Hub that of all nodes; both serve it
// in the same way.
package record

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

type Options struct {
	DB *recorddb.DB
	// Snapshot reads a part of a model's context or an image by its digest.
	Snapshot func(ctx context.Context, name string) ([]byte, error)
	// Status says what a session is doing: one of the domain's statuses.
	Status func(sessionID string) string
	// Ensure fetches the record of a session that is asked for and may be missing.
	// nil means that none is.
	Ensure func(ctx context.Context, sessionID string) error
	// Edited is told of a session whose name or archive a person changed here.
	Edited func(sessionID string)
	// Joined tells a new subscriber of a session what is not in its record. nil
	// means that there is nothing.
	Joined  func(sessionID string, tell func(method string, params any))
	Sockets *serve.Sockets
	Log     serve.Logger
}

type Record struct {
	Options
	stream *stream
	// life outlasts any request.
	life context.Context
	stop context.CancelFunc

	mu sync.Mutex
	// subscribed holds, for each client, how to end what it subscribed to.
	subscribed map[*serve.Client]map[string]func()
}

func New(options Options) *Record {
	life, stop := context.WithCancel(context.Background())
	return &Record{
		Options: options, life: life, stop: stop,
		stream:     &stream{db: options.DB, subs: map[string]map[int]func(domain.Event){}},
		subscribed: map[*serve.Client]map[string]func(){},
	}
}

func (r *Record) Close() { r.stop() }

func (r *Record) ensure(ctx context.Context, sessionID string) error {
	if r.Ensure == nil {
		return nil
	}
	return r.Ensure(ctx, sessionID)
}

// SessionsChanged says that a listing or a session's status changed; the GUI
// reads the list again.
func (r *Record) SessionsChanged() {
	r.Sockets.Notify(serve.IsGUI, "sessions.changed", map[string]any{})
}

// Append accepts an event only of the node that owns its session. The first
// event of an unknown session creates the session.
func (r *Record) Append(ctx context.Context, event domain.Event, nodeID string) error {
	if event.Meta.NodeID != nodeID {
		return domain.Invalid("event.meta.node_id", "must equal the node "+nodeID)
	}
	session, err := r.DB.Session(ctx, event.SessionID)
	if err != nil {
		return err
	}
	if session == nil {
		created := domain.Session{SessionID: event.SessionID, NodeID: nodeID, ProjectID: event.Meta.ProjectID, CreatedAt: event.Ts}
		if session, err = r.DB.EnsureSession(ctx, created); err != nil {
			return err
		}
	}
	if session.NodeID != nodeID {
		return domain.SessionBindingConflict(event.SessionID, session.NodeID, nodeID)
	}
	if err := r.stream.append(ctx, event); err != nil {
		return err
	}
	if event.Kind == "user_message" {
		// The first one names an untitled session.
		r.SessionsChanged()
	}
	return nil
}

// Owner names the node a session belongs to.
func (r *Record) Owner(ctx context.Context, sessionID string) (string, error) {
	session, err := r.DB.Session(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if session == nil {
		return "", domain.SessionNotFound(sessionID)
	}
	return session.NodeID, nil
}

type sessionQuery struct {
	// project filters when hasProject is set; nil then means "in no project".
	project    *string
	hasProject bool
	status     string
	limit      int
}

const (
	defaultSessionLimit = 100
	maxSessionLimit     = 1000
)

func (r *Record) sessions(ctx context.Context, query sessionQuery) ([]domain.SessionSummary, error) {
	if query.limit == 0 {
		query.limit = defaultSessionLimit
	}
	if query.limit < 1 || query.limit > maxSessionLimit {
		return nil, domain.Invalid("limit", fmt.Sprintf("must be an integer between 1 and %d", maxSessionLimit))
	}
	sessions, err := r.DB.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	matching := sessions[:0]
	for _, session := range sessions {
		session.Status = r.Status(session.SessionID)
		sameProject := (session.ProjectID == nil) == (query.project == nil) && (query.project == nil || *query.project == *session.ProjectID)
		if (query.hasProject && !sameProject) || (query.status != "" && session.Status != query.status) {
			continue
		}
		matching = append(matching, session)
	}
	slices.SortFunc(matching, func(a, b domain.SessionSummary) int {
		// Nodes and the Hub write different precisions, so the text does not order them.
		left, _ := domain.ParseTime(a.UpdatedAt)
		right, _ := domain.ParseTime(b.UpdatedAt)
		if order := right.Compare(left); order != 0 {
			return order
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
	return matching[:min(query.limit, len(matching))], nil
}

// stream delivers appended events to subscribers. One lock covers append and
// subscribe, so nothing can slip between a replay and the live events. Sinks
// only queue, so holding it while delivering is safe.
type stream struct {
	db   *recorddb.DB
	mu   sync.Mutex
	next int
	subs map[string]map[int]func(domain.Event)
}

func (s *stream) append(ctx context.Context, event domain.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.AppendEvent(ctx, event); err != nil {
		return err
	}
	for _, sink := range s.subs[event.SessionID] {
		sink(event)
	}
	return nil
}

// subscribe calls ready once the replay is known to be possible, then sends
// the replay and every later event to sink.
func (s *stream) subscribe(ctx context.Context, sessionID string, after *string, ready func(), sink func(domain.Event)) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	replay := []domain.Event{}
	for cursor := after; ; {
		const page = 500
		events, err := s.db.ReadEvents(ctx, recorddb.EventQuery{SessionID: &sessionID, AfterEventID: cursor, Limit: page})
		if err != nil {
			return nil, err
		}
		replay = append(replay, events...)
		if len(events) < page {
			break
		}
		cursor = &events[len(events)-1].EventID
	}
	ready()
	for _, event := range replay {
		sink(event)
	}
	s.next++
	id := s.next
	if s.subs[sessionID] == nil {
		s.subs[sessionID] = map[int]func(domain.Event){}
	}
	s.subs[sessionID][id] = sink
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs[sessionID], id)
		if len(s.subs[sessionID]) == 0 {
			delete(s.subs, sessionID)
		}
	}, nil
}
