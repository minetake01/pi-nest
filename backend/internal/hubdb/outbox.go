package hubdb

import (
	"context"
	"database/sql"
	"errors"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

// A node keeps the record of its own sessions in a database of the same form,
// so that it works without the Hub. The outbox lists, in order, what the Hub
// has not been given yet.
const outboxSchema = `
CREATE TABLE IF NOT EXISTS outbox (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  ref TEXT NOT NULL,
  refused TEXT
);
`

const (
	ParcelEvent    = "event"
	ParcelSession  = "session"
	ParcelProject  = "project"
	ParcelSnapshot = "snapshot"
)

// Parcel names one thing the Hub has to be given; its content is read when it
// is sent.
type Parcel struct {
	Seq       int64
	Kind, Ref string
}

// OpenNode opens a node's own record. Whatever is written to it is also put
// into the outbox, in the same transaction.
func OpenNode(ctx context.Context, path string) (*DB, error) {
	db, err := Open(ctx, path)
	if err != nil {
		return nil, err
	}
	if _, err := db.sql.ExecContext(ctx, outboxSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	db.queued = make(chan struct{}, 1)
	return db, nil
}

// Queued signals that the outbox got something new.
func (d *DB) Queued() <-chan struct{} { return d.queued }

func (d *DB) enqueue(ctx context.Context, tx *sql.Tx, kind, ref string) error {
	if d.queued == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO outbox (kind, ref) VALUES (?, ?)", kind, ref)
	return err
}

func (d *DB) signal() {
	if d.queued == nil {
		return
	}
	select {
	case d.queued <- struct{}{}:
	default:
	}
}

// change runs one statement and, if it changed anything, queues what it changed.
func (d *DB) change(ctx context.Context, kind, ref, statement string, args ...any) (int64, error) {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return 0, err
	}
	if err := d.enqueue(ctx, tx, kind, ref); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	d.signal()
	return count, nil
}

// QueueSnapshot queues a snapshot, which the database itself does not hold.
func (d *DB) QueueSnapshot(ctx context.Context, digest string) error {
	if _, err := d.sql.ExecContext(ctx, `INSERT INTO outbox (kind, ref) SELECT ?1, ?2
	  WHERE NOT EXISTS (SELECT 1 FROM outbox WHERE kind = ?1 AND ref = ?2)`, ParcelSnapshot, digest); err != nil {
		return err
	}
	d.signal()
	return nil
}

// NextParcel is the oldest one that waits, or nil.
func (d *DB) NextParcel(ctx context.Context) (*Parcel, error) {
	var parcel Parcel
	err := d.sql.QueryRowContext(ctx, "SELECT seq, kind, ref FROM outbox WHERE refused IS NULL ORDER BY seq LIMIT 1").Scan(&parcel.Seq, &parcel.Kind, &parcel.Ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &parcel, err
}

func (d *DB) Delivered(ctx context.Context, parcel Parcel) error {
	_, err := d.sql.ExecContext(ctx, "DELETE FROM outbox WHERE seq = ?", parcel.Seq)
	return err
}

// Refuse sets a parcel aside that the Hub does not take, so that it holds up no
// other. It is kept, and RetryRefused offers it again.
func (d *DB) Refuse(ctx context.Context, parcel Parcel, reason string) error {
	_, err := d.sql.ExecContext(ctx, "UPDATE outbox SET refused = ? WHERE seq = ?", reason, parcel.Seq)
	return err
}

func (d *DB) RetryRefused(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx, "UPDATE outbox SET refused = NULL")
	d.signal()
	return err
}

// Waiting counts what the Hub has not got, and gives the reason for which it
// refused the oldest of that.
func (d *DB) Waiting(ctx context.Context) (count int, refused string, err error) {
	err = d.sql.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE((
	  SELECT refused FROM outbox WHERE refused IS NOT NULL ORDER BY seq LIMIT 1), '') FROM outbox`).Scan(&count, &refused)
	return count, refused, err
}

// SessionState is a session with what a person set on it.
func (d *DB) SessionState(ctx context.Context, id string) (session *domain.Session, archived bool, err error) {
	if session, err = d.Session(ctx, id); err != nil || session == nil {
		return nil, false, err
	}
	err = d.sql.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM archived_sessions WHERE session_id = ?)", id).Scan(&archived)
	return session, archived, err
}

// ImportSession takes over a whole session from the Hub, or nothing: a session
// that is here is complete.
func (d *DB) ImportSession(ctx context.Context, session domain.Session, archived bool, events []domain.Event) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sessions (session_id, node_id, project_id, cwd, title, created_at)
	  VALUES (?, ?, ?, ?, ?, ?)`, session.SessionID, session.NodeID, session.ProjectID, session.Cwd, session.Title, session.CreatedAt)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	if archived {
		if _, err := tx.ExecContext(ctx, "INSERT INTO archived_sessions (session_id, archived_at) VALUES (?, ?)", session.SessionID, domain.Now()); err != nil {
			return err
		}
	}
	for _, event := range events {
		args, err := eventRow(event)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insertEvent, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AdoptSession takes over what a person set on the Hub. It does nothing while
// a change of the same session waits for the Hub, because that may be newer.
func (d *DB) AdoptSession(ctx context.Context, id string, title *string, archived bool) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var waiting bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM outbox WHERE kind = ? AND ref = ?)", ParcelSession, id).Scan(&waiting); err != nil || waiting {
		return err
	}
	if title != nil {
		if _, err := tx.ExecContext(ctx, "UPDATE sessions SET title = ? WHERE session_id = ?", *title, id); err != nil {
			return err
		}
	}
	if archived {
		_, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO archived_sessions (session_id, archived_at) VALUES (?, ?)", id, domain.Now())
	} else {
		_, err = tx.ExecContext(ctx, "DELETE FROM archived_sessions WHERE session_id = ?", id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// AdoptProjects takes over the Hub's projects. An address of a repository leads
// to the project the Hub has for it.
func (d *DB) AdoptProjects(ctx context.Context, projects []domain.Project) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, project := range projects {
		if _, err := tx.ExecContext(ctx, `INSERT INTO projects (project_id, name, created_at) VALUES (?, ?, ?)
		  ON CONFLICT(project_id) DO UPDATE SET name = excluded.name`, project.ProjectID, project.Name, project.CreatedAt); err != nil {
			return err
		}
		for _, alias := range project.Aliases {
			if _, err := tx.ExecContext(ctx, `INSERT INTO project_aliases (alias, project_id) VALUES (?, ?)
			  ON CONFLICT(alias) DO UPDATE SET project_id = excluded.project_id`, alias, project.ProjectID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// EnsureProject takes a project a node made while it was away from the Hub. An
// address that another project got in the meantime stays with that one.
func (d *DB) EnsureProject(ctx context.Context, project domain.Project) (*domain.Project, error) {
	aliases := []string{}
	for _, alias := range project.Aliases {
		normalized, err := domain.NormalizeGitRemote(alias)
		if err != nil {
			return nil, err
		}
		aliases = append(aliases, normalized)
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO projects (project_id, name, created_at) VALUES (?, ?, ?)", project.ProjectID, project.Name, domain.Now()); err != nil {
		return nil, err
	}
	for _, alias := range aliases {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO project_aliases (alias, project_id) VALUES (?, ?)", alias, project.ProjectID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.Project(ctx, project.ProjectID)
}
