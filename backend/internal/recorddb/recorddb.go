// Package recorddb is the SQLite database of a record: the append-only event log
// and what belongs to it. The Hub has one for all nodes, a node one for itself.
package recorddb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

const schemaVersion = 2

const schema = `
CREATE TABLE IF NOT EXISTS canonical_events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL,
  parent_session_id TEXT,
  ts TEXT NOT NULL,
  actor TEXT NOT NULL,
  kind TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  node_id TEXT NOT NULL,
  host_os TEXT NOT NULL,
  project_id TEXT,
  git_head TEXT
);

CREATE INDEX IF NOT EXISTS canonical_events_session_seq
  ON canonical_events(session_id, seq);
CREATE INDEX IF NOT EXISTS canonical_events_project_seq
  ON canonical_events(project_id, seq);
CREATE INDEX IF NOT EXISTS canonical_events_kind_seq
  ON canonical_events(kind, seq);

CREATE TRIGGER IF NOT EXISTS canonical_events_no_update
BEFORE UPDATE ON canonical_events
BEGIN
  SELECT RAISE(ABORT, 'canonical_events is append-only: UPDATE is forbidden');
END;

CREATE TRIGGER IF NOT EXISTS canonical_events_no_delete
BEFORE DELETE ON canonical_events
BEGIN
  SELECT RAISE(ABORT, 'canonical_events is append-only: DELETE is forbidden');
END;

CREATE TRIGGER IF NOT EXISTS canonical_events_no_replace
BEFORE INSERT ON canonical_events
WHEN EXISTS (
  SELECT 1 FROM canonical_events WHERE event_id = NEW.event_id
)
BEGIN
  SELECT RAISE(ABORT, 'canonical_events is append-only: duplicate event_id');
END;

CREATE TABLE IF NOT EXISTS projects (
  project_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS project_aliases (
  alias TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(project_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS project_aliases_project_id
  ON project_aliases(project_id);

CREATE TABLE IF NOT EXISTS cursors (
  name TEXT PRIMARY KEY,
  last_processed_event_id TEXT NOT NULL
    REFERENCES canonical_events(event_id),
  updated_at TEXT NOT NULL
);

CREATE TRIGGER IF NOT EXISTS cursors_monotonic
BEFORE UPDATE OF last_processed_event_id ON cursors
WHEN (
  SELECT seq FROM canonical_events
  WHERE event_id = NEW.last_processed_event_id
) < (
  SELECT seq FROM canonical_events
  WHERE event_id = OLD.last_processed_event_id
)
BEGIN
  SELECT RAISE(ABORT, 'cursor must advance monotonically');
END;

CREATE TABLE IF NOT EXISTS sessions (
  session_id TEXT PRIMARY KEY,
  node_id TEXT NOT NULL,
  project_id TEXT,
  cwd TEXT,
  title TEXT,
  created_at TEXT NOT NULL
);

-- An archived session is only put away in the GUI: it can still be read,
-- searched and continued.
CREATE TABLE IF NOT EXISTS archived_sessions (
  session_id TEXT PRIMARY KEY REFERENCES sessions(session_id),
  archived_at TEXT NOT NULL
);

-- What was said in one of these sessions is never made into memories.
CREATE TABLE IF NOT EXISTS no_memory_sessions (
  session_id TEXT PRIMARY KEY REFERENCES sessions(session_id)
);

CREATE TABLE IF NOT EXISTS memory_runs (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id TEXT NOT NULL UNIQUE,
  payload_json TEXT NOT NULL
);
`

type DB struct {
	sql *sql.DB
	// queued is set for a node's own record, which has an outbox.
	queued chan struct{}
}

func Open(ctx context.Context, path string) (*DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absolute), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	location := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(absolute)}
	if !strings.HasPrefix(location.Path, "/") {
		location.Path = "/" + location.Path
	}
	location.RawQuery = url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)"},
		"_txlock": {"immediate"},
	}.Encode()
	handle, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	// This process is the only writer; one connection keeps every statement in order.
	handle.SetMaxOpenConns(1)
	db := &DB{sql: handle}
	if err := db.initialize(ctx); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("open the record %s: %w", path, err)
	}
	return db, nil
}

func (d *DB) initialize(ctx context.Context) error {
	var version, tables int
	if err := d.sql.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err := d.sql.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'canonical_events'").Scan(&tables); err != nil {
		return err
	}
	if tables > 0 && version != schemaVersion {
		return fmt.Errorf("schema version %d is not supported (expected %d)", version, schemaVersion)
	}
	if _, err := d.sql.ExecContext(ctx, schema); err != nil {
		return err
	}
	_, err := d.sql.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
	return err
}

func (d *DB) Close() error { return d.sql.Close() }

func isConstraint(err error) bool {
	var failure *sqlite.Error
	return errors.As(err, &failure) && failure.Code()&0xff == sqlite3.SQLITE_CONSTRAINT
}

const insertEvent = `INSERT INTO canonical_events (
	    event_id, session_id, parent_session_id, ts, actor, kind,
	    payload_json, node_id, host_os, project_id, git_head
	  ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func eventRow(event domain.Event) ([]any, error) {
	payload, err := domain.Marshal(event.Payload)
	return []any{event.EventID, event.SessionID, event.ParentSessionID, event.Ts, event.Actor, event.Kind,
		string(payload), event.Meta.NodeID, event.Meta.HostOS, event.Meta.ProjectID, event.Meta.GitHead}, err
}

func (d *DB) AppendEvent(ctx context.Context, event domain.Event) error {
	args, err := eventRow(event)
	if err != nil {
		return err
	}
	_, err = d.change(ctx, ParcelEvent, event.EventID, insertEvent, args...)
	if isConstraint(err) {
		return domain.DuplicateEvent(event.EventID)
	}
	return err
}

const eventColumns = `seq, event_id, session_id, parent_session_id, ts, actor, kind,
	payload_json, node_id, host_os, project_id, git_head`

func (d *DB) events(ctx context.Context, query string, args ...any) ([]domain.Event, error) {
	events := []domain.Event{}
	err := d.eachEvent(ctx, func(event domain.Event) bool {
		events = append(events, event)
		return true
	}, query, args...)
	return events, err
}

// eachEvent reads events until there are no more or take says that it has enough.
func (d *DB) eachEvent(ctx context.Context, take func(domain.Event) bool, query string, args ...any) error {
	rows, err := d.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var event domain.Event
		var payload string
		if err := rows.Scan(&event.Seq, &event.EventID, &event.SessionID, &event.ParentSessionID, &event.Ts,
			&event.Actor, &event.Kind, &payload, &event.Meta.NodeID, &event.Meta.HostOS,
			&event.Meta.ProjectID, &event.Meta.GitHead); err != nil {
			return err
		}
		decoded, err := domain.Decode([]byte(payload))
		if err != nil {
			return fmt.Errorf("event %s has invalid payload JSON: %w", event.EventID, err)
		}
		object, ok := decoded.(domain.Object)
		if !ok {
			return fmt.Errorf("event %s has a payload that is not an object", event.EventID)
		}
		event.Payload = object
		if !take(event) {
			return nil
		}
	}
	return rows.Err()
}
func (d *DB) Event(ctx context.Context, id string) (*domain.Event, error) {
	events, err := d.events(ctx, "SELECT "+eventColumns+" FROM canonical_events WHERE event_id = ?", id)
	if err != nil || len(events) == 0 {
		return nil, err
	}
	return &events[0], nil
}

// EventQuery selects a scan. BeforeSeq and BeforeEventID read backwards: the
// closest Limit events before it, still returned in append order. The number of
// an event differs between the Hub and its node; its id does not.
type EventQuery struct {
	SessionID     *string
	ProjectID     *string
	AfterSeq      *int64
	BeforeSeq     *int64
	AfterEventID  *string
	BeforeEventID *string
	Kinds         []string
	Actors        []string
	// ForMemory leaves out the sessions that are kept out of memory.
	ForMemory bool
	Limit     int
}

const (
	defaultReadLimit   = 500
	maxReadLimit       = 5000
	defaultSearchLimit = 50
	maxSearchLimit     = 500
)

func limitOf(value, fallback, maximum int) (int, error) {
	if value == 0 {
		return fallback, nil
	}
	if value < 1 || value > maximum {
		return 0, domain.Invalid("limit", fmt.Sprintf("must be an integer between 1 and %d", maximum))
	}
	return value, nil
}

func (q EventQuery) check() error {
	switch {
	case q.AfterSeq != nil && q.AfterEventID != nil:
		return domain.Invalid("after_seq", "cannot be combined with after_event_id")
	case (q.AfterSeq != nil || q.AfterEventID != nil) && (q.BeforeSeq != nil || q.BeforeEventID != nil):
		return domain.Invalid("before_seq", "cannot be combined with after_seq or after_event_id")
	case q.BeforeSeq != nil && q.BeforeEventID != nil:
		return domain.Invalid("before_seq", "cannot be combined with before_event_id")
	case q.AfterSeq != nil && *q.AfterSeq < 0:
		return domain.Invalid("after_seq", "must be a non-negative integer")
	case q.SessionID != nil && *q.SessionID == "":
		return domain.Invalid("session_id", "must be a non-empty string")
	case q.AfterEventID != nil && q.SessionID == nil:
		return domain.Invalid("after_event_id", "requires session_id so the cursor is unambiguous")
	case q.BeforeEventID != nil && q.SessionID == nil:
		return domain.Invalid("before_event_id", "requires session_id so the cursor is unambiguous")
	}
	return nil
}

// seqOf is where an event stands in its session.
func (d *DB) seqOf(ctx context.Context, sessionID, eventID string) (int64, error) {
	cursor, err := d.Event(ctx, eventID)
	if err != nil {
		return 0, err
	}
	if cursor == nil {
		return 0, domain.InvalidCursor(sessionID, eventID, "cursor event does not exist")
	}
	if cursor.SessionID != sessionID {
		return 0, domain.InvalidCursor(sessionID, eventID, "cursor event belongs to another session")
	}
	return cursor.Seq, nil
}

// membership selects every event of the sessions a project owns: those that
// name it, and the earlier events of a session that joined it later.
const membership = `session_id IN (
  SELECT session_id FROM canonical_events
  WHERE project_id = ?
  UNION
  SELECT session_id FROM canonical_events
  WHERE project_id IS NOT NULL
  GROUP BY session_id
  HAVING MAX(CASE WHEN project_id = ? THEN 1 ELSE 0 END) = 1
    AND MAX(seq) = (
      SELECT MAX(inner_event.seq) FROM canonical_events inner_event
      WHERE inner_event.session_id = canonical_events.session_id
        AND inner_event.project_id IS NOT NULL
    )
)`

// sessionKind is the kind where a session is asked for as well. The plus keeps
// SQLite from going through all events of that kind instead of the session's.
const sessionKind = "+kind"

type filter struct {
	conditions []string
	args       []any
}

func (f *filter) add(condition string, args ...any) {
	f.conditions = append(f.conditions, condition)
	f.args = append(f.args, args...)
}

func (f *filter) in(column string, values []string) {
	if len(values) == 0 {
		return
	}
	args := make([]any, len(values))
	for index, value := range values {
		args[index] = value
	}
	f.add(column+" IN (?"+strings.Repeat(", ?", len(values)-1)+")", args...)
}

func (f *filter) where() string {
	if len(f.conditions) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(f.conditions, " AND ")
}

func (d *DB) ReadEvents(ctx context.Context, query EventQuery) ([]domain.Event, error) {
	if err := query.check(); err != nil {
		return nil, err
	}
	limit, err := limitOf(query.Limit, defaultReadLimit, maxReadLimit)
	if err != nil {
		return nil, err
	}
	var f filter
	if query.SessionID != nil {
		f.add("session_id = ?", *query.SessionID)
	}
	if query.ProjectID != nil {
		f.add(membership, *query.ProjectID, *query.ProjectID)
	}
	if query.SessionID != nil {
		f.in(sessionKind, query.Kinds)
	} else {
		f.in("kind", query.Kinds)
	}
	f.in("actor", query.Actors)
	if query.ForMemory {
		f.add("session_id NOT IN (SELECT session_id FROM no_memory_sessions)")
	}
	if query.AfterSeq != nil {
		f.add("seq > ?", *query.AfterSeq)
	}
	if query.BeforeEventID != nil {
		seq, err := d.seqOf(ctx, *query.SessionID, *query.BeforeEventID)
		if err != nil {
			return nil, err
		}
		query.BeforeSeq = &seq
	}
	if query.BeforeSeq != nil {
		f.add("seq < ?", *query.BeforeSeq)
	}
	if query.AfterEventID != nil {
		seq, err := d.seqOf(ctx, *query.SessionID, *query.AfterEventID)
		if err != nil {
			return nil, err
		}
		f.add("seq > ?", seq)
	}
	order := "ASC"
	if query.BeforeSeq != nil {
		order = "DESC"
	}
	events, err := d.events(ctx, "SELECT "+eventColumns+" FROM canonical_events"+f.where()+" ORDER BY seq "+order+" LIMIT ?", append(f.args, limit)...)
	if err != nil {
		return nil, err
	}
	if query.BeforeSeq != nil {
		sort.Slice(events, func(a, b int) bool { return events[a].Seq < events[b].Seq })
	}
	return events, nil
}

// Activity is one event of what a session ran, without what was said.
type Activity struct {
	EventID string          `json:"event_id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// SessionActivity returns every measured model call and the span of every tool
// that ran, in append order. A tool's output can be large and is left out.
func (d *DB) SessionActivity(ctx context.Context, sessionID string) ([]Activity, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT event_id, kind, CASE WHEN kind <> 'tool_result' THEN payload_json ELSE json_object(
	    'started_at', json_extract(payload_json, '$.started_at'), 'duration_ms', json_extract(payload_json, '$.duration_ms')) END
	  FROM canonical_events
	  WHERE session_id = ? AND kind IN ('turn_usage', 'side_usage', 'tool_result') AND json_extract(payload_json, '$.started_at') IS NOT NULL
	  ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activity := []Activity{}
	for rows.Next() {
		var item Activity
		var payload string
		if err := rows.Scan(&item.EventID, &item.Kind, &payload); err != nil {
			return nil, err
		}
		item.Payload = json.RawMessage(payload)
		activity = append(activity, item)
	}
	return activity, rows.Err()
}

// SessionMemoryEvents returns what was said in a session and where memories came
// into it: the notes of the monitor and the results of the named tools. The other
// results can be large and are not read.
func (d *DB) SessionMemoryEvents(ctx context.Context, sessionID string, tools []string) ([]domain.Event, error) {
	var f filter
	f.add("session_id = ?", sessionID)
	f.add(sessionKind + " IN ('user_message', 'session_monitor_note', 'tool_result')")
	f.in("CASE WHEN kind <> 'tool_result' THEN ? ELSE json_extract(payload_json, '$.name') END", tools)
	// What is not a result passes as if it were of the first tool.
	args := append([]any{f.args[0], tools[0]}, f.args[1:]...)
	return d.events(ctx, "SELECT "+eventColumns+" FROM canonical_events"+f.where()+" ORDER BY seq", args...)
}

type SearchQuery struct {
	Query     string
	SessionID *string
	ProjectID *string
	Limit     int
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// Match is an event with the place where the text was found in it.
type Match struct {
	domain.Event
	Excerpt string `json:"excerpt"`
}

// SearchEvents returns the newest matches first.
func (d *DB) SearchEvents(ctx context.Context, query SearchQuery) ([]Match, error) {
	if strings.TrimSpace(query.Query) == "" {
		return nil, domain.Invalid("query", "must not be blank")
	}
	limit, err := limitOf(query.Limit, defaultSearchLimit, maxSearchLimit)
	if err != nil {
		return nil, err
	}
	// Whatever is found in a text is also in the JSON of it, written as JSON does.
	// SQLite is quick to leave out the events without it.
	written, err := domain.Marshal(query.Query)
	if err != nil {
		return nil, err
	}
	var f filter
	f.add(`payload_json LIKE ? ESCAPE '\'`, "%"+likeEscaper.Replace(string(written[1:len(written)-1]))+"%")
	// The call that is asked about has the same words.
	f.add("kind <> 'permission_requested'")
	if query.SessionID != nil {
		f.add("session_id = ?", *query.SessionID)
	}
	if query.ProjectID != nil {
		f.add(membership, *query.ProjectID, *query.ProjectID)
	}
	matches := []Match{}
	err = d.eachEvent(ctx, func(event domain.Event) bool {
		if excerpt, ok := event.Find(query.Query); ok {
			matches = append(matches, Match{event, excerpt})
		}
		return len(matches) < limit
	}, "SELECT "+eventColumns+" FROM canonical_events"+f.where()+" ORDER BY seq DESC", f.args...)
	return matches, err
}

// The plus is there for the reason sessionKind gives.
const listSessions = `SELECT s.session_id, s.project_id, s.node_id, s.cwd,
	    COALESCE(s.title, (
	      SELECT json_extract(q.payload_json, '$.text') FROM canonical_events q
	      WHERE q.session_id = s.session_id AND q.actor = 'user' AND +q.kind = 'user_message'
	      ORDER BY q.seq ASC LIMIT 1
	    )),
	    COALESCE((
	      SELECT e.ts FROM canonical_events e
	      WHERE e.session_id = s.session_id ORDER BY e.seq DESC LIMIT 1
	    ), s.created_at),
	    s.session_id IN (SELECT session_id FROM archived_sessions),
	    s.session_id IN (SELECT session_id FROM no_memory_sessions)
	  FROM sessions s`

func (d *DB) Sessions(ctx context.Context) ([]domain.SessionSummary, error) {
	rows, err := d.sql.QueryContext(ctx, listSessions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := []domain.SessionSummary{}
	for rows.Next() {
		session := domain.SessionSummary{Status: "idle"}
		if err := rows.Scan(&session.SessionID, &session.ProjectID, &session.NodeID, &session.Cwd, &session.Title, &session.UpdatedAt, &session.Archived, &session.NoMemory); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (d *DB) Session(ctx context.Context, id string) (*domain.Session, error) {
	var session domain.Session
	err := d.sql.QueryRowContext(ctx, `SELECT session_id, node_id, project_id, cwd, title, created_at,
	    session_id IN (SELECT session_id FROM archived_sessions),
	    session_id IN (SELECT session_id FROM no_memory_sessions)
	  FROM sessions WHERE session_id = ?`, id).
		Scan(&session.SessionID, &session.NodeID, &session.ProjectID, &session.Cwd, &session.Title, &session.CreatedAt, &session.Archived, &session.NoMemory)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// EnsureSession creates the session unless it exists and returns the record
// that holds, which may belong to another node.
func (d *DB) EnsureSession(ctx context.Context, session domain.Session) (*domain.Session, error) {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sessions (session_id, node_id, project_id, cwd, title, created_at)
	  VALUES (?, ?, ?, ?, NULL, ?)`, session.SessionID, session.NodeID, session.ProjectID, session.Cwd, session.CreatedAt)
	if err != nil {
		return nil, err
	}
	created, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if session.NoMemory {
		// In the same transaction, so that nobody sees the session without it.
		if err := keepOutOfMemory(ctx, tx, session); err != nil {
			return nil, err
		}
	}
	if created > 0 {
		if err := d.enqueue(ctx, tx, ParcelSession, session.SessionID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if created > 0 {
		d.signal()
	}
	return d.Session(ctx, session.SessionID)
}

// keepOutOfMemory does nothing to a session of another node.
func keepOutOfMemory(ctx context.Context, tx *sql.Tx, session domain.Session) error {
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO no_memory_sessions (session_id)
	  SELECT session_id FROM sessions WHERE session_id = ? AND node_id = ?`, session.SessionID, session.NodeID)
	return err
}

func changed(result sql.Result, err error, missing error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return missing
	}
	return err
}

func (d *DB) SetSessionTitle(ctx context.Context, id, title string) error {
	count, err := d.change(ctx, ParcelSession, id, "UPDATE sessions SET title = ? WHERE session_id = ?", title, id)
	if err == nil && count == 0 {
		return domain.SessionNotFound(id)
	}
	return err
}

// SetSessionArchived does nothing to a session that already is as asked.
func (d *DB) SetSessionArchived(ctx context.Context, id string, archived bool) error {
	if !archived {
		_, err := d.change(ctx, ParcelSession, id, "DELETE FROM archived_sessions WHERE session_id = ?", id)
		return err
	}
	_, err := d.change(ctx, ParcelSession, id, "INSERT OR IGNORE INTO archived_sessions (session_id, archived_at) VALUES (?, ?)", id, domain.Now())
	return err
}

func (d *DB) AppendMemoryRun(ctx context.Context, run domain.MemoryRun) error {
	run.Seq = 0
	payload, err := domain.Marshal(run)
	if err != nil {
		return err
	}
	_, err = d.sql.ExecContext(ctx, "INSERT INTO memory_runs (run_id, payload_json) VALUES (?, ?)", run.RunID, string(payload))
	return err
}

// MemoryRuns returns the newest runs first.
func (d *DB) MemoryRuns(ctx context.Context, limit int) ([]domain.MemoryRun, error) {
	return d.memoryRuns(ctx, "SELECT seq, payload_json FROM memory_runs ORDER BY seq DESC LIMIT ?", limit)
}

// MemoryRunsOver returns the completed runs that worked through any of the events
// between two numbers, oldest first.
func (d *DB) MemoryRunsOver(ctx context.Context, from, to int64) ([]domain.MemoryRun, error) {
	return d.memoryRuns(ctx, `SELECT seq, payload_json FROM memory_runs
	  WHERE json_extract(payload_json, '$.from_seq') <= ? AND json_extract(payload_json, '$.to_seq') >= ?
	    AND json_extract(payload_json, '$.status') = 'completed'
	  ORDER BY seq`, to, from)
}

func (d *DB) MemoryRun(ctx context.Context, id string) (*domain.MemoryRun, error) {
	runs, err := d.memoryRuns(ctx, "SELECT seq, payload_json FROM memory_runs WHERE run_id = ?", id)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return &runs[0], nil
}

// ForgetLeftOut removes from the runs what they say about the given messages.
func (d *DB) ForgetLeftOut(ctx context.Context, eventIDs []string) error {
	runs, err := d.MemoryRuns(ctx, -1)
	if err != nil {
		return err
	}
	for _, run := range runs {
		before := len(run.LeftOut)
		run.LeftOut = slices.DeleteFunc(run.LeftOut, func(left domain.LeftOut) bool { return slices.Contains(eventIDs, left.EventID) })
		if len(run.LeftOut) == before {
			continue
		}
		run.Seq = 0
		payload, err := domain.Marshal(run)
		if err != nil {
			return err
		}
		if _, err := d.sql.ExecContext(ctx, "UPDATE memory_runs SET payload_json = ? WHERE run_id = ?", string(payload), run.RunID); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) memoryRuns(ctx context.Context, query string, args ...any) ([]domain.MemoryRun, error) {
	rows, err := d.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []domain.MemoryRun{}
	for rows.Next() {
		var seq int64
		var payload string
		if err := rows.Scan(&seq, &payload); err != nil {
			return nil, err
		}
		run, err := decodeRun(payload)
		if err != nil {
			return nil, fmt.Errorf("memory run %d has invalid payload JSON: %w", seq, err)
		}
		run.Seq = seq
		runs = append(runs, run)
	}
	return runs, rows.Err()
}
