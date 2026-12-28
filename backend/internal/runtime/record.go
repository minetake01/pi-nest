package runtime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hub"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// The node keeps the record of its own sessions and serves it to the GUIs, so
// that they work without the Hub. sync.go brings it to the Hub.

// openRecord needs the snapshots to be open.
func (r *Runtime) openRecord(ctx context.Context) error {
	db, err := hubdb.OpenNode(ctx, filepath.Join(r.config.StateDir, "record.sqlite"))
	if err != nil {
		return err
	}
	r.recordDB = db
	r.record, err = hub.New(hub.Options{
		Node: &hub.OwnNode{
			Name:    r.config.NodeID,
			Timeout: 30 * time.Second, Handle: r.obey, Ensure: r.ensureRecorded, Sync: r.syncState, Follow: r.followDevices,
		},
		DB: db, Blobs: snapshotBlobs{r.snapshots}, Dir: r.config.StateDir, Key: r.key, Devices: r.devices,
		HeartbeatInterval: time.Minute, HeartbeatTimeout: time.Hour, Logger: r.logger,
	}, hub.NewTurns())
	if err != nil {
		return err
	}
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
		r.record.Close()
	}
	if r.recordDB != nil {
		_ = r.recordDB.Close()
	}
}

// publishStatus tells the GUI at once and the Hub when it is there: a
// registration carries the same.
func (r *Runtime) publishStatus(ctx context.Context) error {
	if r.record == nil {
		return nil
	}
	status, err := r.nodeStatus(ctx)
	if err != nil {
		return err
	}
	r.record.SetNodeStatus(status)
	raise(r.statusChanged)
	return nil
}

// snapshotBlobs shows the node's snapshots as the Hub stores them.
type snapshotBlobs struct{ store *snapshot.Store }

func (b snapshotBlobs) Get(_ context.Context, key string) (blob.Object, error) {
	data, err := b.store.Packed(snapshot.Digest(key[strings.LastIndex(key, "/")+1:]))
	if errors.Is(err, fs.ErrNotExist) {
		return blob.Object{}, domain.BlobNotFound(key)
	}
	return blob.Object{Data: data}, err
}

func (snapshotBlobs) Put(context.Context, string, []byte, string) (blob.Metadata, error) {
	return blob.Metadata{}, errors.New("a node's record takes no objects")
}

func (snapshotBlobs) Head(context.Context, string) (*blob.Metadata, error) { return nil, nil }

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
