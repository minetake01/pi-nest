package runtime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/liveoutput"
	"github.com/minetake01/pod-harness/backend/internal/record"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
	"github.com/minetake01/pod-harness/backend/internal/serve"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// The node keeps the record of its own sessions and serves it to the GUIs, so
// that they work without the Hub. sync.go brings it to the Hub.

// openRecord needs the snapshots to be open.
func (r *Runtime) openRecord(ctx context.Context) error {
	db, err := recorddb.OpenNode(ctx, filepath.Join(r.config.StateDir, "record.sqlite"))
	if err != nil {
		return err
	}
	r.recordDB = db
	r.sockets = serve.NewSockets(r.devices, r.onlyGUIs(), r, r.log)
	r.record = record.New(record.Options{
		DB: db, Snapshot: r.snapshot, Status: r.live.Status, Ensure: r.ensureRecorded, Sockets: r.sockets, Log: r.log,
		Joined: func(sessionID string, tell func(method string, params any)) {
			r.output.Show(sessionID, func(piece liveoutput.Piece) { tell("session.stream", piece) })
			r.tellJobs(sessionID, tell)
		},
	})
	r.output = liveoutput.New(func(piece liveoutput.Piece) { r.record.Tell(piece.SessionID, "session.stream", piece) })
	r.snapshots.OnStored(func(ctx context.Context, digest snapshot.Digest) error {
		return db.QueueSnapshot(ctx, digest.String())
	})
	return nil
}

func (r *Runtime) closeRecord() {
	if r.server != nil {
		_ = os.Remove(trust.EndpointPath(r.config.StateDir))
		_ = r.server.Close()
	}
	if r.ownListener != nil {
		_ = r.ownListener.Close()
		_ = r.tunnels.Close()
	}
	if r.listener != nil {
		_ = r.listener.Close()
	}
	if r.record != nil {
		r.sockets.Close()
		r.record.Close()
	}
	if r.recordDB != nil {
		_ = r.recordDB.Close()
	}
}

func (r *Runtime) snapshot(_ context.Context, digest string) ([]byte, error) {
	data, err := r.snapshots.Get(snapshot.Digest(digest))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, domain.BlobNotFound(digest)
	}
	return data, err
}

// projectDirectory is where new sessions look up their project. What the Hub
// knows is asked for while it is there, so that two PCs seldom make the same
// project twice.
type projectDirectory struct{ runtime *Runtime }

func (d projectDirectory) FindProjectByAlias(ctx context.Context, alias string) (*domain.Project, error) {
	found, err := d.runtime.recordDB.ProjectByAlias(ctx, alias)
	if found != nil || err != nil || !d.runtime.online() {
		return found, err
	}
	ctx, cancel := context.WithTimeout(ctx, hubQuery)
	defer cancel()
	project, err := d.runtime.client.FindProjectByAlias(ctx, alias)
	if err != nil {
		// Without an answer the project begins here.
		d.runtime.logger(fmt.Sprintf("[node] look up project: %v", err))
		return nil, nil
	}
	if project != nil {
		err = d.runtime.recordDB.AdoptProjects(ctx, []domain.Project{*project})
	}
	return project, err
}

func (d projectDirectory) CreateProject(ctx context.Context, name string, aliases []string) (*domain.Project, error) {
	return d.runtime.recordDB.CreateProject(ctx, name, aliases)
}

func (d projectDirectory) ListProjects(ctx context.Context) ([]domain.Project, error) {
	return d.runtime.recordDB.Projects(ctx)
}
