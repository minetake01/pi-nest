package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/transport"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// OwnNode makes this the part of a node that GUIs talk to: it keeps the record of
// that node's sessions and nothing else, so a GUI and a node need no Hub that
// understands them. What all PCs share stays with the Hub.
type OwnNode struct {
	Name, HostOS, Run string
	// Timeout is how long the answer to an instruction usually may take.
	Timeout time.Duration
	// Handle carries out what a GUI signed, and signs the answer.
	Handle func(ctx context.Context, instruction trust.Signed) (trust.Signed, error)
	// Ensure fetches the record of an older session if it is missing.
	Ensure func(ctx context.Context, sessionID string) error
	// Sync tells what the Hub has not been given yet.
	Sync func(context.Context) (any, error)
	// Follow takes the device log a GUI knows, whose entries prove themselves.
	Follow func([]trust.Signed) error
}

// ownNode stands for the node where a connection is named.
const ownNode = "own-node"

// ownRoutes are read-only.
var ownRoutes = []string{
	"/api/events", "/api/events/search", "/api/events/{id}", "/api/sessions/{id}/activity", "/api/projects", "/api/snapshots/{digest}",
}

// NodeHandler serves the GUIs that connect to the node.
func (h *Hub) NodeHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", h.relay.upgrade)
	routes := h.routes()
	for _, path := range ownRoutes {
		endpoints := methods{"GET": routes[path]["GET"]}
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { h.serve(w, r, h.gui, endpoints) })
	}
	return mux
}

func (h *Hub) gui(r *http.Request) (principal, error) {
	who, err := h.device(r)
	if err == nil {
		err = who.require(guiOnly)
	}
	return who, err
}

// SetNodeStatus says what the node offers now.
func (h *Hub) SetNodeStatus(projects []transport.Project, addresses []string, approvalMode string) {
	state := nodeState{
		NodeID: h.Node.Name, HostOS: h.Node.HostOS, Run: h.Node.Run, Projects: []nodeProject{}, Addresses: addresses, Config: &nodeConfig{ApprovalMode: approvalMode},
	}
	for _, project := range projects {
		state.Projects = append(state.Projects, nodeProject{ProjectID: project.ProjectID, LocalPath: project.LocalPath})
	}
	h.nodes.replace(state)
	h.relay.nodesChanged()
}

// AppendEvent records an event of the node.
func (h *Hub) AppendEvent(ctx context.Context, event hubclient.CanonicalEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	value, err := domain.Decode(data)
	if err != nil {
		return err
	}
	_, err = h.appendEvent(ctx, value, h.Node.Name, nil)
	return err
}

// NodeNotify is what the node tells its GUIs.
func (h *Hub) NodeNotify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return h.relay.nodeTold(h.Node.Name, ownNode, method, raw)
}

// Tell sends something to all GUIs of the node.
func (h *Hub) Tell(method string, params any) { h.relay.notify(isUI, method, params) }

// HarnessTool answers the tools that only read sessions.
func (h *Hub) HarnessTool(ctx context.Context, name string, args map[string]any, project *string) (json.RawMessage, error) {
	data, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	value, err := domain.Decode(data)
	if err != nil {
		return nil, err
	}
	object, _ := value.(domain.Object)
	result, err := h.readTool(ctx, project, name, object)
	if err != nil {
		return nil, err
	}
	return domain.Marshal(result)
}

// SessionsChanged says that the record changed by another way than a request.
func (h *Hub) SessionsChanged() { h.relay.sessionsChanged() }

// DevicesChanged cuts off the GUIs that no longer belong.
func (h *Hub) DevicesChanged() { h.relay.devicesChanged() }

// handleOwn answers what a node is asked besides its sessions.
func (r *relay) handleOwn(c *client, message *protocol.Message) (any, error) {
	switch message.Method {
	case "hub.hello":
		return map[string]any{"protocol_version": protocolVersion, "hub_version": Version}, nil
	case "nodes.list":
		return map[string]any{"nodes": r.hub.nodes.list()}, nil
	case "permissions.list":
		return map[string]any{"permissions": r.hub.turns.waiting()}, nil
	case "nodes.instruct":
		return r.instruct(c, message.Params)
	case "node_record.sync":
		return r.hub.Node.Sync(r.life)
	case "devices.follow":
		var body struct {
			Log []trust.Signed `json:"log"`
		}
		if err := json.Unmarshal(message.Params, &body); err != nil {
			return nil, domain.Invalid("params", err.Error())
		}
		return map[string]any{"ok": true}, r.hub.Node.Follow(body.Log)
	}
	return nil, &domain.Error{RPC: domain.RPCMethodNotFound, Message: "Only the Hub answers " + message.Method}
}

// tellOwner lets a node know that a person changed one of its sessions here.
func (r *relay) tellOwner(sessionID string) {
	owner, err := r.owner(sessionID)
	if err != nil {
		return
	}
	r.notify(func(c *client) bool { return c.nodeID == owner }, "sessions.changed", map[string]any{})
}

// getSession gives a node what it needs to keep the record of its session.
func (h *Hub) getSession(c *call) error {
	id := c.PathValue("id")
	session, archived, err := h.DB.SessionState(c.Context(), id)
	if err != nil {
		return err
	}
	if session == nil {
		return domain.SessionNotFound(id)
	}
	return c.send(200, map[string]any{"session": map[string]any{
		"session_id": session.SessionID, "node_id": session.NodeID, "project_id": session.ProjectID, "cwd": session.Cwd,
		"title": session.Title, "created_at": session.CreatedAt, "archived": archived,
	}})
}

// putSession takes over what a node keeps of one of its sessions. An untitled
// one says nothing about the title.
func (h *Hub) putSession(c *call) error {
	body, err := c.json()
	if err != nil {
		return err
	}
	check := &domain.Check{}
	record := check.Object(body, "session")
	session := domain.Session{
		SessionID: c.PathValue("id"), NodeID: c.who.nodeID,
		ProjectID: check.Nullable(domain.Field(record, "project_id"), "session.project_id"),
		Cwd:       check.Nullable(domain.Field(record, "cwd"), "session.cwd"),
		CreatedAt: check.Time(domain.Field(record, "created_at"), "session.created_at"),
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
	if title != nil && (stored.Title == nil || *stored.Title != *title) {
		if err := h.DB.SetSessionTitle(c.Context(), session.SessionID, *title); err != nil {
			return err
		}
	}
	if err := h.DB.SetSessionArchived(c.Context(), session.SessionID, archived); err != nil {
		return err
	}
	h.relay.sessionsChanged()
	return c.send(200, map[string]any{"ok": true})
}
