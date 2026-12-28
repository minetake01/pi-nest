package hub

import (
	"fmt"
	"slices"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

type nodeProject struct {
	ProjectID string  `json:"project_id"`
	LocalPath *string `json:"local_path"`
}

type nodeConfig struct {
	ApprovalMode string `json:"approval_mode"`
}

type nodeState struct {
	NodeID   string        `json:"node_id"`
	HostOS   string        `json:"host_os"`
	Online   bool          `json:"online"`
	Projects []nodeProject `json:"projects"`
	// Addresses are where a GUI can try to reach the node directly.
	Addresses    []string    `json:"addresses"`
	Epoch        int64       `json:"epoch"`
	RegisteredAt string      `json:"registered_at"`
	LastSeenAt   string      `json:"last_seen_at"`
	Config       *nodeConfig `json:"config"`
	// Run names the node's current run, which every instruction is for.
	Run string `json:"run"`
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

func (r *nodeRegistry) epoch(id string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if node := r.find(id); node != nil {
		return node.Epoch, true
	}
	return 0, false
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

func parseNodeProjects(c *domain.Check, value any) []nodeProject {
	items := c.Array(value, "params.projects")
	projects := make([]nodeProject, 0, len(items))
	for index, item := range items {
		path := fmt.Sprintf("params.projects[%d]", index)
		record := c.Object(item, path)
		projects = append(projects, nodeProject{
			ProjectID: c.String(domain.Field(record, "project_id"), path+".project_id"),
			LocalPath: c.Nullable(domain.Field(record, "local_path"), path+".local_path"),
		})
	}
	return projects
}

func parseNodeConfig(c *domain.Check, value any) *nodeConfig {
	if value == nil || domain.IsMissing(value) {
		return nil
	}
	record := c.Object(value, "params.config")
	return &nodeConfig{ApprovalMode: c.Enum(domain.Field(record, "approval_mode"), "params.config.approval_mode", []string{"supervised", "auto_safe", "allow_all"})}
}
