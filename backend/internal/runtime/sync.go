package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/conn"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/record"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
	"github.com/minetake01/pi-nest/backend/internal/serve"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/version"
)

const (
	// hubQuery bounds what a person or a turn waits for the Hub.
	hubQuery = 10 * time.Second
	// hubTransfer bounds one parcel, which can be a large image.
	hubTransfer = 2 * time.Minute
	resendAfter = 5 * time.Second
)

func raise(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

func (r *Runtime) startSync() {
	ctx, stop := context.WithCancel(context.Background())
	r.stopSync = stop
	loop := func(signal <-chan struct{}, work func(context.Context)) {
		for {
			select {
			case <-ctx.Done():
				return
			case <-signal:
				work(ctx)
			}
		}
	}
	r.syncing.Go(func() { r.deliver(ctx) })
	r.syncing.Go(func() { r.followAddresses(ctx) })
	r.syncing.Go(func() { loop(r.registered, r.catchUp) })
	r.syncing.Go(func() { loop(r.hubChanged, r.adopt) })
	r.syncing.Go(func() { loop(r.importDue, r.importSessions) })
	r.syncing.Go(func() { loop(r.statusChanged, r.tellStatus) })
	r.syncing.Go(func() { r.packResting(ctx) })
}

func (r *Runtime) tellStatus(ctx context.Context) {
	if !r.online() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, hubQuery)
	defer cancel()
	if err := r.transport.PublishStatus(ctx); err != nil {
		r.logger(fmt.Sprintf("[node] publish status: %v", err))
	}
}

func (r *Runtime) online() bool { return r.transport != nil && r.transport.Connected() }

// setHubProblem notes why the Hub gets nothing although it is there.
func (r *Runtime) setHubProblem(problem string) {
	r.mu.Lock()
	changed := r.hubProblem != problem
	r.hubProblem = problem
	r.mu.Unlock()
	if changed {
		if problem != "" {
			r.logger("[sync] " + problem)
		}
		r.sockets.Notify(serve.IsGUI, "node_record.changed", map[string]any{})
	}
}

func (r *Runtime) syncState(ctx context.Context) (any, error) {
	waiting, refused, err := r.recordDB.Waiting(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	return map[string]any{"waiting": waiting, "refused": refused, "problem": r.hubProblem}, err
}

// deliver brings the record to the Hub, oldest first, until ctx ends.
func (r *Runtime) deliver(ctx context.Context) {
	for {
		if r.online() && r.hubReady(ctx) {
			r.deliverWaiting(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-r.recordDB.Queued():
		case <-time.After(resendAfter):
		}
	}
}

// hubReady asks once for each connection whether the Hub is recent enough.
func (r *Runtime) hubReady(ctx context.Context) bool {
	epoch := r.transport.Epoch()
	r.mu.Lock()
	known := r.readyEpoch == epoch
	r.mu.Unlock()
	if known {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, hubQuery)
	defer cancel()
	protocol, err := r.client.Protocol(ctx)
	if err != nil {
		return false
	}
	problem := version.Mismatch(protocol, "このノード")
	r.setHubProblem(problem)
	if problem != "" {
		return false
	}
	r.mu.Lock()
	r.readyEpoch = epoch
	r.mu.Unlock()
	return true
}

func (r *Runtime) deliverWaiting(ctx context.Context) {
	for ctx.Err() == nil && r.online() {
		parcel, err := r.recordDB.NextParcel(ctx)
		if err != nil {
			r.logger(fmt.Sprintf("[sync] read the outbox: %v", err))
			return
		}
		if parcel == nil {
			return
		}
		if !r.deliverOne(ctx, *parcel) {
			return
		}
		if parcel.Kind == recorddb.ParcelSession {
			// The Hub ignores what it is told of a session it does not know.
			r.announce(parcel.Ref)
		}
	}
}

// deliverOne says whether the next one can follow.
func (r *Runtime) deliverOne(ctx context.Context, parcel recorddb.Parcel) bool {
	if parcel.Kind == recorddb.ParcelSession {
		r.exchanging.Lock()
		defer r.exchanging.Unlock()
	}
	err := r.send(ctx, parcel)
	var away *conn.Unreachable
	var refused *conn.Error
	if ctx.Err() != nil || errors.As(err, &away) || (errors.As(err, &refused) && (refused.Temporary() || refused.Status == http.StatusUnauthorized)) {
		return false
	}
	if err != nil {
		r.logger(fmt.Sprintf("[sync] the Hub refused %s %s: %v", parcel.Kind, parcel.Ref, err))
		err = r.recordDB.Refuse(ctx, parcel, err.Error())
		r.sockets.Notify(serve.IsGUI, "node_record.changed", map[string]any{})
	} else {
		err = r.recordDB.Delivered(ctx, parcel)
	}
	if err != nil {
		r.logger(fmt.Sprintf("[sync] update the outbox: %v", err))
	}
	return err == nil
}

func (r *Runtime) send(ctx context.Context, parcel recorddb.Parcel) error {
	ctx, cancel := context.WithTimeout(ctx, hubTransfer)
	defer cancel()
	switch parcel.Kind {
	case recorddb.ParcelEvent:
		event, err := r.recordDB.Event(ctx, parcel.Ref)
		if err != nil {
			return err
		}
		if event == nil {
			return fmt.Errorf("event %s is missing", parcel.Ref)
		}
		// The Hub numbers the events of all nodes itself.
		event.Seq = 0
		return r.client.AppendEvent(ctx, *event)
	case recorddb.ParcelSession:
		session, err := r.recordDB.Session(ctx, parcel.Ref)
		if err != nil {
			return err
		}
		if session == nil {
			return fmt.Errorf("session %s is missing", parcel.Ref)
		}
		return r.client.PutSession(ctx, *session)
	case recorddb.ParcelProject:
		project, err := r.recordDB.Project(ctx, parcel.Ref)
		if err != nil {
			return err
		}
		if project == nil {
			return fmt.Errorf("project %s is missing", parcel.Ref)
		}
		return r.client.EnsureProject(ctx, *project)
	case recorddb.ParcelSnapshot:
		data, err := r.snapshots.Get(snapshot.Digest(parcel.Ref))
		if err != nil {
			return err
		}
		return r.client.PutSnapshot(ctx, parcel.Ref, data)
	}
	return fmt.Errorf("unknown parcel %s", parcel.Kind)
}

// announce tells the Hub again of the turns that run and of what they ask: it
// forgets both with a connection. An empty id means all sessions.
func (r *Runtime) announce(sessionID string) {
	r.mu.Lock()
	sessions := []*liveSession{}
	for id, live := range r.live {
		if sessionID == "" || sessionID == id {
			sessions = append(sessions, live)
		}
	}
	r.mu.Unlock()
	for _, live := range sessions {
		live.mu.Lock()
		if live.running {
			// Under the lock, so that the end of the turn is told after it.
			r.tellHub("session.turn_started", map[string]any{"session_id": live.session.SessionID})
		}
		live.mu.Unlock()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, pending := range r.pending {
		if sessionID == "" || sessionID == pending.sessionID {
			r.tellAsk(pending)
		}
	}
}

// adopt takes over what changed on the Hub while this node did not look.
func (r *Runtime) adopt(ctx context.Context) {
	if !r.online() || !r.hubReady(ctx) {
		return
	}
	if err := r.adoptProjects(ctx); err != nil {
		r.logger(fmt.Sprintf("[sync] projects: %v", err))
	}
	if err := r.adoptSessions(ctx); err != nil {
		r.logger(fmt.Sprintf("[sync] sessions: %v", err))
	}
}

func (r *Runtime) adoptProjects(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, hubTransfer)
	defer cancel()
	projects, err := r.client.ListProjects(ctx)
	if err != nil {
		return err
	}
	if err := r.recordDB.AdoptProjects(ctx, projects); err != nil {
		return err
	}
	r.sockets.Notify(serve.IsGUI, "projects.changed", map[string]any{})
	return nil
}

// adoptSessions takes over names and the archive, which another PC can change.
// What was changed here meanwhile waits in the outbox and is left alone.
func (r *Runtime) adoptSessions(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, hubTransfer)
	defer cancel()
	r.exchanging.Lock()
	defer r.exchanging.Unlock()
	listed, err := r.client.Sessions(ctx)
	if err != nil {
		return err
	}
	sessions, err := r.recordDB.Sessions(ctx)
	if err != nil {
		return err
	}
	known := map[string]domain.SessionSummary{}
	for _, session := range sessions {
		known[session.SessionID] = session
	}
	changed := false
	for _, session := range listed {
		own, ok := known[session.SessionID]
		if !ok {
			continue
		}
		var title *string
		if session.Title != nil && (own.Title == nil || *own.Title != *session.Title) {
			title = session.Title
		}
		if title == nil && own.Archived == session.Archived {
			continue
		}
		if err := r.recordDB.AdoptSession(ctx, session.SessionID, title, session.Archived); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		r.record.SessionsChanged()
	}
	return nil
}

// importSessions fetches the sessions from before this node kept a record.
func (r *Runtime) importSessions(ctx context.Context) {
	ids, err := r.sessions.IDs()
	if err != nil {
		r.logger(fmt.Sprintf("[sync] %v", err))
		return
	}
	// The ids begin with the time, so the latest sessions come first.
	slices.Sort(ids)
	slices.Reverse(ids)
	for _, id := range ids {
		if ctx.Err() != nil || !r.online() {
			return
		}
		if err := r.ensureRecorded(ctx, id); err != nil {
			r.logger(fmt.Sprintf("[sync] import session %s: %v", id, err))
		}
	}
}

// ensureRecorded makes sure that the record holds the whole session before
// anything is added to it.
func (r *Runtime) ensureRecorded(ctx context.Context, id string) error {
	if known, err := r.recordDB.Session(ctx, id); err != nil || known != nil {
		return err
	}
	r.importing.Lock()
	defer r.importing.Unlock()
	if known, err := r.recordDB.Session(ctx, id); err != nil || known != nil {
		return err
	}
	if !r.online() || !r.hubReady(ctx) {
		return errors.New("このセッションの記録は、まだこのノードにありません。このバージョンの Hub に一度接続すると、取り込んで続けられます")
	}
	ctx, cancel := context.WithTimeout(ctx, hubTransfer)
	defer cancel()
	session, err := r.client.Session(ctx, id)
	var refused *conn.Error
	if errors.As(err, &refused) && refused.Code == "session_not_found" {
		stored, err := r.sessions.Load(id)
		if err != nil {
			return err
		}
		return r.recordSession(ctx, domain.Session{SessionID: id, ProjectID: stored.ProjectID, Cwd: &stored.Cwd, CreatedAt: domain.Timestamp(stored.CreatedAt)})
	}
	if err != nil {
		return err
	}
	if session.NodeID != r.config.NodeID {
		return domain.SessionBindingConflict(id, session.NodeID, r.config.NodeID)
	}
	events, err := r.client.Events(ctx, id)
	if err != nil {
		return err
	}
	if err := r.recordDB.ImportSession(ctx, session, events); err != nil {
		return err
	}
	r.record.SessionsChanged()
	return nil
}

// recordSession records a session of this node.
func (r *Runtime) recordSession(ctx context.Context, session domain.Session) error {
	session.NodeID = r.config.NodeID
	_, err := r.recordDB.EnsureSession(ctx, session)
	if err == nil {
		r.record.SessionsChanged()
	}
	return err
}

var errHubAway = errors.New("the Hub cannot be reached")

// HarnessTool asks the Hub, which knows the memory and the sessions of all PCs.
// Without it the node's own sessions can still be read.
func (r *Runtime) HarnessTool(ctx context.Context, name string, args map[string]any, projectID *string) (json.RawMessage, error) {
	away := errHubAway
	if r.online() {
		query, cancel := context.WithTimeout(ctx, 3*hubQuery)
		result, err := r.client.HarnessTool(query, name, args, projectID)
		cancel()
		var unreachable *conn.Unreachable
		if !errors.As(err, &unreachable) || ctx.Err() != nil {
			return result, err
		}
		away = fmt.Errorf("%w: %w", away, err)
	}
	if strings.HasPrefix(name, "memory_") {
		return nil, fmt.Errorf("memory is kept by the Hub, and %w. Go on without it", away)
	}
	data, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	value, err := domain.Decode(data)
	if err != nil {
		return nil, err
	}
	object, _ := value.(domain.Object)
	result, known, err := r.record.Tool(ctx, name, record.NewArgs(object, projectID))
	if err != nil {
		return nil, err
	}
	if !known {
		return nil, away
	}
	return domain.Marshal(struct {
		Note   string `json:"note"`
		Result any    `json:"result"`
	}{"The Hub cannot be reached: this covers only the sessions of this node.", result})
}
