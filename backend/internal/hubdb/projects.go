package hubdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

func decodeRun(payload string) (domain.MemoryRun, error) {
	var run domain.MemoryRun
	err := json.Unmarshal([]byte(payload), &run)
	return run, err
}

func (d *DB) CreateProject(ctx context.Context, name string, aliases []string) (*domain.Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, domain.Invalid("name", "must not be empty")
	}
	normalized := []string{}
	for _, alias := range aliases {
		value, err := domain.NormalizeGitRemote(alias)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, value)
	}
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)
	id, err := domain.NewUUIDv7()
	if err != nil {
		return nil, err
	}
	project := &domain.Project{ProjectID: id, Name: name, Aliases: normalized, CreatedAt: domain.Now()}

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO projects (project_id, name, created_at) VALUES (?, ?, ?)", id, name, project.CreatedAt); err != nil {
		return nil, err
	}
	for _, alias := range normalized {
		if err := addAlias(ctx, tx, id, alias); err != nil {
			return nil, err
		}
	}
	if err := d.enqueue(ctx, tx, ParcelProject, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	d.signal()
	return project, nil
}

func addAlias(ctx context.Context, tx *sql.Tx, projectID, alias string) error {
	var owner string
	err := tx.QueryRowContext(ctx, "SELECT project_id FROM project_aliases WHERE alias = ?", alias).Scan(&owner)
	if err == nil {
		if owner != projectID {
			return domain.ProjectAliasConflict(alias, owner)
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO project_aliases (alias, project_id) VALUES (?, ?)", alias, projectID)
	return err
}

func (d *DB) AddProjectAlias(ctx context.Context, projectID, alias string) (*domain.Project, error) {
	normalized, err := domain.NormalizeGitRemote(alias)
	if err != nil {
		return nil, err
	}
	project, err := d.Project(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, domain.ProjectNotFound(projectID)
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := addAlias(ctx, tx, projectID, normalized); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.Project(ctx, projectID)
}

func (d *DB) SetProjectName(ctx context.Context, id, name string) error {
	result, err := d.sql.ExecContext(ctx, "UPDATE projects SET name = ? WHERE project_id = ?", name, id)
	return changed(result, err, domain.ProjectNotFound(id))
}

func (d *DB) Project(ctx context.Context, id string) (*domain.Project, error) {
	return first(d.projects(ctx, "WHERE p.project_id = ?", id))
}

func (d *DB) ProjectByAlias(ctx context.Context, alias string) (*domain.Project, error) {
	normalized, err := domain.NormalizeGitRemote(alias)
	if err != nil {
		return nil, err
	}
	return first(d.projects(ctx, "WHERE p.project_id = (SELECT project_id FROM project_aliases WHERE alias = ?)", normalized))
}

func (d *DB) Projects(ctx context.Context) ([]domain.Project, error) {
	return d.projects(ctx, "")
}

func first(projects []domain.Project, err error) (*domain.Project, error) {
	if err != nil || len(projects) == 0 {
		return nil, err
	}
	return &projects[0], nil
}

func (d *DB) projects(ctx context.Context, where string, args ...any) ([]domain.Project, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT p.project_id, p.name, p.created_at, a.alias
	  FROM projects p LEFT JOIN project_aliases a ON a.project_id = p.project_id `+where+`
	  ORDER BY p.created_at ASC, p.project_id ASC, a.alias ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []domain.Project{}
	for rows.Next() {
		project := domain.Project{Aliases: []string{}}
		var alias *string
		if err := rows.Scan(&project.ProjectID, &project.Name, &project.CreatedAt, &alias); err != nil {
			return nil, err
		}
		if len(projects) == 0 || projects[len(projects)-1].ProjectID != project.ProjectID {
			projects = append(projects, project)
		}
		if alias != nil {
			last := &projects[len(projects)-1]
			last.Aliases = append(last.Aliases, *alias)
		}
	}
	return projects, rows.Err()
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readCursor(ctx context.Context, from rowQuerier, name string) (*domain.Cursor, error) {
	var cursor domain.Cursor
	err := from.QueryRowContext(ctx, `SELECT c.name, c.last_processed_event_id, c.updated_at, e.seq
	  FROM cursors c JOIN canonical_events e ON e.event_id = c.last_processed_event_id
	  WHERE c.name = ?`, name).Scan(&cursor.Name, &cursor.LastProcessedEventID, &cursor.UpdatedAt, &cursor.Seq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &cursor, nil
}

func (d *DB) Cursor(ctx context.Context, name string) (*domain.Cursor, error) {
	if strings.TrimSpace(name) == "" {
		return nil, domain.Invalid("cursor name", "must not be blank")
	}
	return readCursor(ctx, d.sql, name)
}

// SetCursor advances a cursor by compare-and-swap. A nil expected value means
// the cursor must not exist yet.
func (d *DB) SetCursor(ctx context.Context, name, eventID string, expected *string) (*domain.Cursor, error) {
	if strings.TrimSpace(name) == "" {
		return nil, domain.Invalid("cursor name", "must not be blank")
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current, err := readCursor(ctx, tx, name)
	if err != nil {
		return nil, err
	}
	switch {
	case current == nil && expected != nil:
		return nil, domain.CursorConflict(name, expected, nil)
	case current != nil && (expected == nil || *expected != current.LastProcessedEventID):
		return nil, domain.CursorConflict(name, expected, &current.LastProcessedEventID)
	}
	next := &domain.Cursor{Name: name, LastProcessedEventID: eventID, UpdatedAt: domain.Now()}
	err = tx.QueryRowContext(ctx, "SELECT seq FROM canonical_events WHERE event_id = ?", eventID).Scan(&next.Seq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.CursorEventNotFound(eventID)
	}
	if err != nil {
		return nil, err
	}
	if current != nil && next.Seq < current.Seq {
		return nil, domain.CursorRegression(name, current.LastProcessedEventID, eventID)
	}
	if current != nil && current.LastProcessedEventID == eventID {
		return current, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cursors (name, last_processed_event_id, updated_at) VALUES (?, ?, ?)
	  ON CONFLICT(name) DO UPDATE SET last_processed_event_id = excluded.last_processed_event_id, updated_at = excluded.updated_at`,
		name, eventID, next.UpdatedAt); err != nil {
		return nil, err
	}
	return next, tx.Commit()
}
