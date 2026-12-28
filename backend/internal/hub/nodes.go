package hub

import (
	"fmt"
	"slices"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

// nodeState is what a node said of itself, and whether it is there.
type nodeState struct {
	domain.NodeStatus
	Online       bool   `json:"online"`
	Epoch        int64  `json:"epoch"`
	RegisteredAt string `json:"registered_at"`
	LastSeenAt   string `json:"last_seen_at"`
}

// nodeRegistry is live presence only. Which node owns a session is a stored
// fact that a disconnect cannot change.
type nodeRegistry struct {
	mu    sync.Mutex
	nodes []*nodeState
}

func (r *nodeRegistry) find(id string) *nodeState {
	for _, node := range r.nodes {
		if node.NodeID == id {
			return node
		}
	}
	return nil
}

// register accepts a newer epoch in place of the node's previous connection.
func (r *nodeRegistry) register(node nodeState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.find(node.NodeID)
	if existing != nil && existing.Epoch > node.Epoch {
		return domain.NodeEpochConflict(node.NodeID, node.Epoch)
	}
	if existing != nil && existing.Epoch == node.Epoch && existing.Online {
		return domain.NodeAlreadyRegistered(node.NodeID)
	}
	node.Online = true
	node.RegisteredAt = domain.Now()
	node.LastSeenAt = node.RegisteredAt
	if existing != nil {
		*existing = node
	} else {
		r.nodes = append(r.nodes, &node)
	}
	return nil
}

// replace sets the only node of a node's own record. It has no connection that
// could be lost.
func (r *nodeRegistry) replace(node nodeState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	node.Online = true
	node.RegisteredAt = domain.Now()
	node.LastSeenAt = node.RegisteredAt
	r.nodes = []*nodeState{&node}
}
func (r *nodeRegistry) markOffline(id string, epoch int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if node := r.find(id); node != nil && node.Epoch == epoch {
		node.Online = false
		node.LastSeenAt = domain.Now()
	}
}

// keep forgets the nodes that no longer belong. Another PC may take such a name,
// and its epochs start over.
func (r *nodeRegistry) keep(belongs func(id string) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes = slices.DeleteFunc(r.nodes, func(node *nodeState) bool { return !belongs(node.NodeID) })
}

func (r *nodeRegistry) update(id string, epoch int64, edit func(*nodeState)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	node := r.find(id)
	if node == nil {
		return domain.NodeNotFound(id)
	}
	if node.Epoch != epoch {
		return domain.NodeEpochConflict(id, epoch)
	}
	node.LastSeenAt = domain.Now()
	edit(node)
	return nil
}

func (r *nodeRegistry) list() []nodeState {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]nodeState, 0, len(r.nodes))
	for _, node := range r.nodes {
		result = append(result, *node)
	}
	return result
}

func parseNodeProjects(c *domain.Check, value any) []domain.NodeProject {
	items := c.Array(value, "params.projects")
	projects := make([]domain.NodeProject, 0, len(items))
	for index, item := range items {
		path := fmt.Sprintf("params.projects[%d]", index)
		record := c.Object(item, path)
		projects = append(projects, domain.NodeProject{
			ProjectID: c.String(domain.Field(record, "project_id"), path+".project_id"),
			LocalPath: c.Nullable(domain.Field(record, "local_path"), path+".local_path"),
		})
	}
	return projects
}
