package hub

import (
	"fmt"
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
	NodeID       string        `json:"node_id"`
	HostOS       string        `json:"host_os"`
	Online       bool          `json:"online"`
	Projects     []nodeProject `json:"projects"`
	Epoch        int64         `json:"epoch"`
	RegisteredAt string        `json:"registered_at"`
	LastSeenAt   string        `json:"last_seen_at"`
	Config       *nodeConfig   `json:"config"`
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

func (r *nodeRegistry) markOffline(id string, epoch int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if node := r.find(id); node != nil && node.Epoch == epoch {
		node.Online = false
		node.LastSeenAt = domain.Now()
	}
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

func (r *nodeRegistry) projectPath(id, projectID string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	node := r.find(id)
	if node == nil {
		return "", domain.NodeNotFound(id)
	}
	for _, project := range node.Projects {
		if project.ProjectID == projectID && project.LocalPath != nil {
			return *project.LocalPath, nil
		}
	}
	return "", domain.NodeProjectPathUnavailable(id, projectID)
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
