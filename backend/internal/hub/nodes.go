package hub

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

const (
	closeReplaced = 4001
	closeSilent   = 4002
)

// nodeState is what a node said of itself, and the connection it is there by.
type nodeState struct {
	domain.NodeStatus
	epoch int64
	// client is nil while the node is away.
	client *serve.Client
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

// register accepts a newer epoch in place of the node's previous connection,
// which it returns.
func (r *nodeRegistry) register(node nodeState) (*serve.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.find(node.NodeID)
	if existing == nil {
		r.nodes = append(r.nodes, &node)
		return nil, nil
	}
	if existing.epoch > node.epoch {
		return nil, domain.NodeEpochConflict(node.NodeID, node.epoch)
	}
	if existing.epoch == node.epoch && existing.client != nil {
		return nil, domain.NodeAlreadyRegistered(node.NodeID)
	}
	previous := existing.client
	*existing = node
	return previous, nil
}

// at returns the node that is there by the given connection. The caller holds
// the lock.
func (r *nodeRegistry) at(c *serve.Client) *nodeState {
	if node := r.find(c.Who.NodeID); node != nil && node.client == c {
		return node
	}
	return nil
}

func (r *nodeRegistry) has(c *serve.Client) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.at(c) != nil
}

// left notes that a connection ended, and reports whether a node was there by it.
func (r *nodeRegistry) left(c *serve.Client) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	node := r.at(c)
	if node == nil {
		return false
	}
	node.client = nil
	return true
}

// keep forgets the nodes that no longer belong. Another PC may take such a name,
// and its epochs start over.
func (r *nodeRegistry) keep(belongs func(id string) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes = slices.DeleteFunc(r.nodes, func(node *nodeState) bool { return !belongs(node.NodeID) })
}

func (r *nodeRegistry) update(c *serve.Client, status domain.NodeStatus) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	node := r.at(c)
	if node == nil {
		return domain.Forbidden("Register a node before sending node-scoped operations")
	}
	node.Projects, node.Addresses = status.Projects, status.Addresses
	return nil
}

// client is nil for a node that is away.
func (r *nodeRegistry) client(id string) *serve.Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	if node := r.find(id); node != nil {
		return node.client
	}
	return nil
}

func (r *nodeRegistry) clients() []*serve.Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	clients := []*serve.Client{}
	for _, node := range r.nodes {
		if node.client != nil {
			clients = append(clients, node.client)
		}
	}
	return clients
}

func (r *nodeRegistry) list() []domain.ListedNode {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]domain.ListedNode, 0, len(r.nodes))
	for _, node := range r.nodes {
		result = append(result, domain.ListedNode{NodeStatus: node.NodeStatus, Online: node.client != nil})
	}
	return result
}

func (h *Hub) nodesChanged() {
	h.sockets.Notify(serve.IsGUI, "nodes.changed", map[string]any{"nodes": h.nodes.list()})
}

// tellNode says whether the node is there.
func (h *Hub) tellNode(name, method string, params any) bool {
	c := h.nodes.client(name)
	if c != nil {
		h.sockets.Tell(c, method, params)
	}
	return c != nil
}

// tellOwner lets a node know that a person changed one of its sessions here.
func (h *Hub) tellOwner(sessionID string) {
	if owner, err := h.record.Owner(h.life, sessionID); err == nil {
		h.tellNode(owner, "sessions.changed", map[string]any{})
	}
}

// sweep cuts off the nodes that went silent, as after a power cut.
func (h *Hub) sweep() {
	ticker := time.NewTicker(h.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-h.life.Done():
			return
		case <-ticker.C:
		}
		for _, c := range h.nodes.clients() {
			if c.Silent() > h.HeartbeatTimeout {
				h.log("node %s heartbeat timed out", c.Who.NodeID)
				h.sockets.Cut(c, closeSilent, "Heartbeat timeout")
			}
		}
	}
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

// handleNode takes what a node says of itself.
func (h *Hub) handleNode(c *serve.Client, method string, params domain.Object) (any, error) {
	check := &domain.Check{}
	id := check.String(domain.Field(params, "node_id"), "params.node_id")
	if check.Err != nil {
		return nil, check.Err
	}
	if id != c.Who.NodeID {
		return nil, domain.Forbidden("This device is registered as node " + c.Who.NodeID)
	}
	if method == "node.heartbeat" {
		return map[string]any{"ok": true}, nil
	}
	status := domain.NodeStatus{
		NodeID: id, Addresses: check.Strings(domain.Field(params, "addresses"), "params.addresses"),
		Projects: parseNodeProjects(check, domain.Field(params, "projects")),
	}
	switch method {
	case "node.status":
		if check.Err != nil {
			return nil, check.Err
		}
		if err := h.nodes.update(c, status); err != nil {
			return nil, err
		}
	case "node.register":
		status.Run = check.String(domain.Field(params, "run"), "params.run")
		status.HostOS = check.Enum(domain.Field(params, "host_os"), "params.host_os", domain.HostOSes)
		epoch := check.Count(domain.Field(params, "epoch"), "params.epoch")
		if check.Err != nil {
			return nil, check.Err
		}
		previous, err := h.nodes.register(nodeState{NodeStatus: status, epoch: epoch, client: c})
		if err != nil {
			return nil, err
		}
		if previous != nil {
			h.sockets.Cut(previous, closeReplaced, "Replaced by newer node epoch")
		}
		if c.Closed() {
			// It was cut off while it registered.
			h.nodes.left(c)
		}
	default:
		return nil, serve.Unknown(method)
	}
	h.nodesChanged()
	return map[string]any{"ok": true}, nil
}

// getSession gives a node what it needs to keep the record of its session.
func (h *Hub) getSession(c *serve.Call) error {
	id := c.PathValue("id")
	session, err := h.DB.Session(c.Context(), id)
	if err != nil {
		return err
	}
	if session == nil {
		return domain.SessionNotFound(id)
	}
	return c.Send(200, map[string]any{"session": session})
}

// putSession takes over what a node keeps of one of its sessions. An untitled
// one says nothing about the title.
func (h *Hub) putSession(c *serve.Call) error {
	body, err := c.Value(maxBodyBytes)
	if err != nil {
		return err
	}
	check := &domain.Check{}
	record := check.Object(body, "session")
	session := domain.Session{
		SessionID: c.PathValue("id"), NodeID: c.Who.NodeID,
		ProjectID: check.Nullable(domain.Field(record, "project_id"), "session.project_id"),
		Cwd:       check.Nullable(domain.Field(record, "cwd"), "session.cwd"),
		CreatedAt: check.Time(domain.Field(record, "created_at"), "session.created_at"),
		NoMemory:  check.Bool(domain.Field(record, "no_memory"), "session.no_memory"),
	}
	var title *string
	if value := domain.Field(record, "title"); value != nil && !domain.IsMissing(value) {
		text := check.Prose(value, "session.title")
		title = &text
	}
	archived := check.Bool(domain.Field(record, "archived"), "session.archived")
	if check.Err != nil {
		return check.Err
	}
	stored, err := h.DB.EnsureSession(c.Context(), session)
	if err != nil {
		return err
	}
	if stored.NodeID != session.NodeID {
		return domain.SessionBindingConflict(session.SessionID, stored.NodeID, session.NodeID)
	}
	// Its node decides where a session belongs.
	if err := h.DB.MoveSession(c.Context(), session.SessionID, session.ProjectID, session.Cwd); err != nil {
		return err
	}
	if title != nil && (stored.Title == nil || *stored.Title != *title) {
		if err := h.DB.SetSessionTitle(c.Context(), session.SessionID, *title); err != nil {
			return err
		}
	}
	if err := h.DB.SetSessionArchived(c.Context(), session.SessionID, archived); err != nil {
		return err
	}
	h.record.SessionsChanged()
	return c.Send(200, map[string]any{"ok": true})
}
