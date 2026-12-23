package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
)

const (
	protocolVersion   = 3
	maxMessageBytes   = 16 << 20
	socketWriteLimit  = 30 * time.Second
	sidecarInstall    = 10 * time.Minute
	sidecarStart      = time.Minute
	sessionCreateTime = time.Minute
)

type nodeRoute struct {
	method  string
	timeout time.Duration
}

// nodeRoutes are GUI requests handed to the addressed node as they are; only
// the node knows what is valid for it.
var nodeRoutes = map[string]nodeRoute{
	"nodes.models":                    {method: "agent.node_models"},
	"nodes.set_defaults":              {method: "agent.node_set_defaults"},
	"nodes.settings":                  {method: "agent.node_settings"},
	"nodes.update_settings":           {method: "agent.node_update_settings"},
	"nodes.set_provider":              {method: "agent.node_set_provider"},
	"nodes.remove_provider":           {method: "agent.node_remove_provider"},
	"nodes.set_manual_model":          {method: "agent.node_set_manual_model"},
	"nodes.remove_manual_model":       {method: "agent.node_remove_manual_model"},
	"nodes.commands":                  {method: "agent.node_commands"},
	"nodes.list_folders":              {method: "agent.node_list_folders"},
	"nodes.set_project_folder":        {method: "agent.node_set_project_folder"},
	"nodes.sidecar_status":            {method: "agent.sidecar_status"},
	"nodes.sidecar_check_update":      {method: "agent.sidecar_check_update"},
	"nodes.sidecar_install":           {method: "agent.sidecar_install", timeout: sidecarInstall},
	"nodes.sidecar_update":            {method: "agent.sidecar_update", timeout: sidecarInstall},
	"nodes.sidecar_start":             {method: "agent.sidecar_start", timeout: sidecarStart},
	"nodes.sidecar_credentials":       {method: "agent.sidecar_credentials"},
	"nodes.sidecar_delete_credential": {method: "agent.sidecar_delete_credential"},
	"nodes.sidecar_oauth_start":       {method: "agent.sidecar_oauth_start"},
	"nodes.sidecar_oauth_status":      {method: "agent.sidecar_oauth_status"},
	"nodes.sidecar_oauth_callback":    {method: "agent.sidecar_oauth_callback"},
	"nodes.sidecar_oauth_cancel":      {method: "agent.sidecar_oauth_cancel"},
}

var sessionRoutes = map[string]string{
	"sessions.cancel":     "agent.session_cancel",
	"sessions.get_config": "agent.session_get_config",
	"sessions.snapshots":  "agent.session_snapshots",
}

// client is one socket. Messages are queued and written by one goroutine, so
// a slow reader never holds up the event log.
type client struct {
	id  string
	ws  *websocket.Conn
	who principal

	mu       sync.Mutex
	role     string
	nodeID   string
	epoch    int64
	lastSeen time.Time
	subs     map[string]func()
	queue    [][]byte
	closed   bool
	wake     chan struct{}
	gone     chan struct{}
}

type pendingCall struct {
	client *client
	answer chan *protocol.Message
}

type relay struct {
	hub      *Hub
	upgrader websocket.Upgrader
	stop     context.CancelFunc
	// life outlasts any request: a turn goes on after the GUI that asked left.
	life context.Context

	mu      sync.Mutex
	clients map[*client]bool
	nodes   map[string]*client
	pending map[int64]pendingCall
	nextID  int64
}

func newRelay(hub *Hub) *relay {
	life, stop := context.WithCancel(context.Background())
	r := &relay{
		hub: hub, life: life, stop: stop,
		clients: map[*client]bool{}, nodes: map[string]*client{}, pending: map[int64]pendingCall{},
		// The bearer token authenticates the socket, and no browser page has it.
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
	}
	go r.sweep()
	return r
}

func (r *relay) close() {
	r.stop()
	r.mu.Lock()
	clients := make([]*client, 0, len(r.clients))
	for c := range r.clients {
		clients = append(clients, c)
	}
	r.mu.Unlock()
	for _, c := range clients {
		c.shut(websocket.CloseGoingAway, "Hub shutting down")
		r.drop(c)
	}
}

func (r *relay) upgrade(w http.ResponseWriter, request *http.Request) {
	who, err := r.hub.verifier.authenticate(request.Header.Get("Authorization"))
	if err == nil {
		err = who.require(anyone)
	}
	if err != nil {
		r.hub.sendError(w, err)
		return
	}
	id, err := domain.NewUUIDv7()
	if err != nil {
		r.hub.sendError(w, err)
		return
	}
	ws, err := r.upgrader.Upgrade(w, request, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(maxMessageBytes)
	c := &client{id: id, ws: ws, who: who, lastSeen: time.Now(), subs: map[string]func(){}, wake: make(chan struct{}, 1), gone: make(chan struct{})}
	r.mu.Lock()
	r.clients[c] = true
	r.mu.Unlock()
	go c.write()
	r.read(c)
	r.drop(c)
}

func (c *client) enqueue(message []byte) {
	c.mu.Lock()
	if !c.closed {
		c.queue = append(c.queue, message)
	}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) write() {
	defer c.ws.Close()
	for {
		c.mu.Lock()
		queue := c.queue
		c.queue = nil
		c.mu.Unlock()
		for _, message := range queue {
			_ = c.ws.SetWriteDeadline(time.Now().Add(socketWriteLimit))
			if err := c.ws.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		}
		if len(queue) > 0 {
			continue
		}
		select {
		case <-c.wake:
		case <-c.gone:
			return
		}
	}
}

func (c *client) shut(code int, reason string) {
	_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
}

func (r *relay) drop(c *client) {
	r.mu.Lock()
	if !r.clients[c] {
		r.mu.Unlock()
		return
	}
	delete(r.clients, c)
	c.mu.Lock()
	c.closed = true
	nodeID, epoch, subs := c.nodeID, c.epoch, c.subs
	c.subs = map[string]func(){}
	c.mu.Unlock()
	close(c.gone)
	wasNode := nodeID != "" && r.nodes[nodeID] == c
	if wasNode {
		delete(r.nodes, nodeID)
	}
	for id, call := range r.pending {
		if call.client == c {
			delete(r.pending, id)
			close(call.answer)
		}
	}
	r.mu.Unlock()
	for _, unsubscribe := range subs {
		unsubscribe()
	}
	if wasNode {
		r.hub.nodes.markOffline(nodeID, epoch)
		r.nodesChanged()
	}
}

func (r *relay) sweep() {
	ticker := time.NewTicker(r.hub.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.life.Done():
			return
		case <-ticker.C:
		}
		r.mu.Lock()
		silent := []*client{}
		for _, c := range r.nodes {
			c.mu.Lock()
			if time.Since(c.lastSeen) > r.hub.HeartbeatTimeout {
				silent = append(silent, c)
			}
			c.mu.Unlock()
		}
		r.mu.Unlock()
		for _, c := range silent {
			r.hub.log("node %s heartbeat timed out", c.nodeID)
			c.shut(4002, "Heartbeat timeout")
			r.drop(c)
		}
	}
}

func (r *relay) notify(targets func(*client) bool, method string, params any) {
	message, err := protocol.MarshalNotification(method, params)
	if err != nil {
		r.hub.log("encode %s: %v", method, err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.clients {
		c.mu.Lock()
		wanted := targets(c)
		c.mu.Unlock()
		if wanted {
			c.enqueue(message)
		}
	}
}

func isUI(c *client) bool { return c.role == "ui" }

func (r *relay) nodesChanged() {
	r.notify(isUI, "hub.nodes_changed", map[string]any{"nodes": r.hub.nodes.list()})
}

// sessionsChanged says that a listing or a session's status changed; the GUI
// reads the list again.
func (r *relay) sessionsChanged() { r.notify(isUI, "hub.sessions_changed", map[string]any{}) }

func (r *relay) definitionsChanged() {
	r.notify(func(c *client) bool { return c.role == "node" && c.nodeID != "" }, "definitions.changed", map[string]any{})
}

func (r *relay) read(c *client) {
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		c.mu.Lock()
		c.lastSeen = time.Now()
		c.mu.Unlock()
		null := json.RawMessage("null")
		if !json.Valid(data) {
			r.fail(c, null, &domain.Error{RPC: domain.RPCParseError, Message: "Invalid JSON"})
			continue
		}
		message, err := protocol.Parse(data)
		if err != nil {
			r.fail(c, null, &domain.Error{RPC: domain.RPCInvalidRequest, Message: err.Error()})
			continue
		}
		switch {
		case message.IsRequest():
			go func() {
				result, err := r.handle(c, message)
				if err != nil {
					r.fail(c, message.ID, err)
				} else if result != nil {
					r.answer(c, message.ID, result)
				}
			}()
		case message.IsNotification():
			// In place, so that a node's messages keep their order.
			if err := r.nodeNotification(c, message); err != nil {
				r.hub.log("node notification failed: %v", err)
			}
		case message.IsResponse():
			r.nodeAnswered(c, message)
		default:
			r.fail(c, null, &domain.Error{RPC: domain.RPCInvalidRequest, Message: "a JSON-RPC message needs a method or an id"})
		}
	}
}

func (r *relay) answer(c *client, id json.RawMessage, result any) {
	message, err := protocol.MarshalResult(id, result)
	if err != nil {
		r.fail(c, id, err)
		return
	}
	c.enqueue(message)
}

func (r *relay) fail(c *client, id json.RawMessage, err error) {
	rpc := &protocol.RPCError{Code: domain.RPCInternalError, Message: "Internal server error"}
	var failure *domain.Error
	var relayed *protocol.RPCError
	switch {
	case errors.As(err, &relayed):
		rpc = relayed
	case errors.As(err, &failure):
		rpc = &protocol.RPCError{Code: failure.RPC, Message: failure.Message}
		if failure.Data != nil {
			data := map[string]any{"kind": failure.Code}
			for key, value := range failure.Data {
				data[key] = value
			}
			rpc.Data, _ = json.Marshal(data)
		}
	default:
		r.hub.log("unhandled RPC error: %v", err)
	}
	message, err := protocol.MarshalError(id, rpc)
	if err != nil {
		r.hub.log("encode RPC error: %v", err)
		return
	}
	c.enqueue(message)
}

func (r *relay) nodeAnswered(c *client, message *protocol.Message) {
	var id int64
	if json.Unmarshal(message.ID, &id) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	call, ok := r.pending[id]
	if !ok || call.client != c {
		return
	}
	delete(r.pending, id)
	call.answer <- message
}

// callNode waits without a limit when timeout is negative: a turn takes as
// long as it takes, and a lost node ends the wait.
func (r *relay) callNode(nodeID, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	if timeout == 0 {
		timeout = r.hub.NodeRequestTimeout
	}
	r.mu.Lock()
	node := r.nodes[nodeID]
	if node == nil {
		r.mu.Unlock()
		return nil, domain.NodeNotFound(nodeID)
	}
	r.nextID++
	id := r.nextID
	answer := make(chan *protocol.Message, 1)
	r.pending[id] = pendingCall{client: node, answer: answer}
	r.mu.Unlock()

	message, err := protocol.MarshalRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	node.enqueue(message)
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case response, ok := <-answer:
		if !ok {
			return nil, domain.NodeDisconnected(nodeID)
		}
		if response.Error != nil {
			return nil, response.Error
		}
		if response.Result == nil {
			return json.RawMessage("null"), nil
		}
		return response.Result, nil
	case <-expired:
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		return nil, &domain.Error{RPC: domain.RPCHubError, Message: fmt.Sprintf("Node %s timed out handling %s", nodeID, method)}
	}
}

func (r *relay) nodeNotification(c *client, message *protocol.Message) error {
	c.mu.Lock()
	nodeID := c.nodeID
	c.mu.Unlock()
	if nodeID == "" {
		return nil
	}
	value, err := domain.Decode(message.Params)
	if err != nil {
		return err
	}
	params, _ := value.(domain.Object)
	sessionID, _ := params["session_id"].(string)
	session, err := r.hub.DB.Session(r.life, sessionID)
	if err != nil {
		return err
	}
	if session == nil || session.NodeID != nodeID {
		return fmt.Errorf("node %s cannot emit %s for session %s", nodeID, message.Method, sessionID)
	}
	switch message.Method {
	case "session.stream":
		r.notify(func(c *client) bool { return c.subs[sessionID] != nil }, message.Method, message.Params)
	case "session.permission_requested":
		check := &domain.Check{}
		requestID := check.String(domain.Field(params, "request_id"), "params.request_id")
		if check.Err != nil {
			return check.Err
		}
		r.hub.turns.ask(sessionID, requestID, params)
		r.notify(isUI, message.Method, message.Params)
		r.sessionsChanged()
	}
	return nil
}

func (c *client) bind(role string, scopes []string) error {
	if err := c.who.require(scopes); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.role == "" {
		c.role = role
	}
	if c.role != role {
		return domain.Invalid("role", "Connection already bound to role "+c.role)
	}
	return nil
}

func (r *relay) handle(c *client, message *protocol.Message) (any, error) {
	params := domain.Object{}
	if len(message.Params) > 0 {
		value, err := domain.Decode(message.Params)
		if err != nil {
			return nil, err
		}
		object, ok := value.(domain.Object)
		if !ok {
			return nil, domain.Invalid("params", "expected an object")
		}
		params = object
	}
	method := message.Method
	if strings.HasPrefix(method, "node.") {
		if err := c.bind("node", nodeOnly); err != nil {
			return nil, err
		}
		return r.handleNode(c, method, params)
	}
	scopes := uiOnly
	switch method {
	case "hub.hello", "nodes.list", "sessions.list", "sessions.subscribe", "sessions.unsubscribe", "permissions.list":
		scopes = uiReader
	}
	if err := c.bind("ui", scopes); err != nil {
		return nil, err
	}
	check := &domain.Check{}
	if route, ok := nodeRoutes[method]; ok {
		nodeID := check.String(domain.Field(params, "node_id"), "params.node_id")
		if check.Err != nil {
			return nil, check.Err
		}
		delete(params, "node_id")
		return r.callNode(nodeID, route.method, params, route.timeout)
	}
	if strings.HasPrefix(method, "sessions.") {
		return r.handleSession(c, message, params)
	}
	switch method {
	case "hub.hello":
		return map[string]any{"protocol_version": protocolVersion, "hub_version": Version}, nil
	case "nodes.list":
		return map[string]any{"nodes": r.hub.nodes.list()}, nil
	case "projects.set_name":
		id := check.String(domain.Field(params, "project_id"), "params.project_id")
		name := check.Prose(domain.Field(params, "name"), "params.name")
		if check.Err != nil {
			return nil, check.Err
		}
		if err := r.hub.DB.SetProjectName(r.life, id, name); err != nil {
			return nil, err
		}
		r.notify(isUI, "hub.projects_changed", map[string]any{})
		return map[string]any{"ok": true}, nil
	case "permissions.list":
		return map[string]any{"permissions": r.hub.turns.waiting()}, nil
	case "permissions.respond":
		id := check.String(domain.Field(params, "session_id"), "params.session_id")
		requestID := check.String(domain.Field(params, "request_id"), "params.request_id")
		decision := check.Enum(domain.Field(params, "decision"), "params.decision", []string{"allow_once", "reject_once"})
		if check.Err != nil {
			return nil, check.Err
		}
		nodeID, err := r.owner(id)
		if err != nil {
			return nil, err
		}
		r.hub.turns.answered(id, requestID)
		r.sessionsChanged()
		return r.callNode(nodeID, "agent.permission_respond", map[string]any{"session_id": id, "request_id": requestID, "decision": decision}, 0)
	}
	// The Hub's own sidecar can take minutes to install, like a node's.
	ctx, cancel := context.WithTimeout(r.life, sidecarInstall)
	defer cancel()
	result, ok, err := r.hub.handleModels(ctx, method, message.Params)
	if !ok {
		return nil, &domain.Error{RPC: domain.RPCMethodNotFound, Message: "Unknown method: " + method}
	}
	var known *domain.Error
	if err != nil && !errors.As(err, &known) {
		// These failures explain what a person has to fix, as a node's do.
		return nil, &protocol.RPCError{Code: domain.RPCHubError, Message: err.Error()}
	}
	return result, err
}

func (r *relay) handleNode(c *client, method string, params domain.Object) (any, error) {
	check := &domain.Check{}
	id := check.String(domain.Field(params, "node_id"), "params.node_id")
	epoch := int64(0)
	if value := domain.Field(params, "epoch"); method != "node.register" || !domain.IsMissing(value) {
		epoch = check.Count(value, "params.epoch")
	}
	node := nodeState{NodeID: id, Epoch: epoch}
	if method == "node.register" {
		node.HostOS = check.Enum(domain.Field(params, "host_os"), "params.host_os", domain.HostOSes)
	}
	if method == "node.register" || method == "node.status" {
		node.Projects = parseNodeProjects(check, domain.Field(params, "projects"))
		node.Config = parseNodeConfig(check, domain.Field(params, "config"))
	}
	if check.Err != nil {
		return nil, check.Err
	}
	c.mu.Lock()
	bound := c.nodeID
	c.mu.Unlock()

	if method == "node.register" {
		if c.who.nodeID != "" && c.who.nodeID != id {
			return nil, domain.Forbidden("Token bound to node "+c.who.nodeID, scopeNode)
		}
		if bound != "" && bound != id {
			return nil, domain.Forbidden("Connection is already bound to node "+bound, scopeNode)
		}
		if err := r.hub.nodes.register(node); err != nil {
			return nil, err
		}
		r.mu.Lock()
		previous := r.nodes[id]
		r.nodes[id] = c
		c.mu.Lock()
		c.nodeID, c.epoch = id, epoch
		c.mu.Unlock()
		r.mu.Unlock()
		if previous != nil && previous != c {
			previous.shut(4001, "Replaced by newer node epoch")
			r.drop(previous)
		}
		r.nodesChanged()
		return map[string]any{"node_id": id, "registered_at": domain.Now(), "epoch": epoch}, nil
	}

	if bound == "" {
		return nil, domain.Forbidden("Register a node before sending node-scoped operations", scopeNode)
	}
	if bound != id {
		return nil, domain.Forbidden(fmt.Sprintf("This connection belongs to node %s, not %s", bound, id), scopeNode)
	}
	switch method {
	case "node.heartbeat":
		if err := r.hub.nodes.update(id, epoch, func(state *nodeState) { state.Online = true }); err != nil {
			return nil, err
		}
		return map[string]any{"node_id": id, "online": true, "server_time": domain.Now()}, nil
	case "node.status":
		if err := r.hub.nodes.update(id, epoch, func(state *nodeState) { state.Config, state.Projects = node.Config, node.Projects }); err != nil {
			return nil, err
		}
		r.nodesChanged()
		return map[string]any{"ok": true}, nil
	default:
		return nil, &domain.Error{RPC: domain.RPCMethodNotFound, Message: "Unknown method: " + method}
	}
}

func (r *relay) owner(sessionID string) (string, error) {
	session, err := r.hub.DB.Session(r.life, sessionID)
	if err != nil {
		return "", err
	}
	if session == nil {
		return "", domain.SessionNotFound(sessionID)
	}
	return session.NodeID, nil
}

func (r *relay) handleSession(c *client, message *protocol.Message, params domain.Object) (any, error) {
	check := &domain.Check{}
	switch message.Method {
	case "sessions.list":
		query := sessionQuery{}
		if value := domain.Field(params, "project_id"); !domain.IsMissing(value) {
			query.project, query.hasProject = check.Nullable(value, "params.project_id"), true
		}
		if value := domain.Field(params, "status"); !domain.IsMissing(value) {
			query.status = check.Enum(value, "params.status", domain.SessionStatuses)
		}
		if value := domain.Field(params, "limit"); !domain.IsMissing(value) {
			query.limit = int(check.Integer(value, "params.limit", 1, maxSessionLimit))
		}
		if check.Err != nil {
			return nil, check.Err
		}
		sessions, err := r.hub.sessions(r.life, query)
		return map[string]any{"sessions": sessions}, err
	case "sessions.create":
		return r.createSession(params)
	}

	id := check.String(domain.Field(params, "session_id"), "params.session_id")
	if check.Err != nil {
		return nil, check.Err
	}
	if route, ok := sessionRoutes[message.Method]; ok {
		nodeID, err := r.owner(id)
		if err != nil {
			return nil, err
		}
		return r.callNode(nodeID, route, map[string]any{"session_id": id}, 0)
	}
	switch message.Method {
	case "sessions.subscribe":
		after := check.Optional(domain.Field(params, "after_event_id"), "params.after_event_id")
		if check.Err != nil {
			return nil, check.Err
		}
		return nil, r.subscribe(c, message.ID, id, after)
	case "sessions.unsubscribe":
		c.mu.Lock()
		unsubscribe := c.subs[id]
		delete(c.subs, id)
		c.mu.Unlock()
		if unsubscribe != nil {
			unsubscribe()
		}
		return map[string]any{"ok": true}, nil
	case "sessions.prompt":
		blocks := parsePrompt(check, domain.Field(params, "blocks"))
		if check.Err != nil {
			return nil, check.Err
		}
		return r.prompt(c, id, blocks)
	case "sessions.steer":
		text := check.Prose(domain.Field(params, "text"), "params.text")
		if check.Err != nil {
			return nil, check.Err
		}
		nodeID, err := r.owner(id)
		if err != nil {
			return nil, err
		}
		return r.callNode(nodeID, "agent.session_steer", map[string]any{"session_id": id, "text": text}, 0)
	case "sessions.set_config":
		configID := check.String(domain.Field(params, "config_id"), "params.config_id")
		value := check.Verbatim(domain.Field(params, "value"), "params.value")
		if check.Err != nil {
			return nil, check.Err
		}
		nodeID, err := r.owner(id)
		if err != nil {
			return nil, err
		}
		return r.callNode(nodeID, "agent.session_set_config", map[string]any{"session_id": id, "config_id": configID, "value": value}, 0)
	case "sessions.set_title":
		title := check.Prose(domain.Field(params, "title"), "params.title")
		if check.Err != nil {
			return nil, check.Err
		}
		if err := r.hub.DB.SetSessionTitle(r.life, id, title); err != nil {
			return nil, err
		}
		r.sessionsChanged()
		return map[string]any{"ok": true}, nil
	default:
		return nil, &domain.Error{RPC: domain.RPCMethodNotFound, Message: "Unknown method: " + message.Method}
	}
}

func (r *relay) createSession(params domain.Object) (any, error) {
	check := &domain.Check{}
	nodeID := check.String(domain.Field(params, "node_id"), "params.node_id")
	path := check.Optional(domain.Field(params, "local_path"), "params.local_path")
	project := check.Optional(domain.Field(params, "project_id"), "params.project_id")
	if path != nil && project != nil {
		check.Fail("params", "at most one of local_path or project_id is allowed")
	}
	request := map[string]any{}
	for _, key := range []string{"model", "thinking_level"} {
		if value := check.Optional(domain.Field(params, key), "params."+key); value != nil {
			request[key] = *value
		}
	}
	if check.Err != nil {
		return nil, check.Err
	}
	if project != nil {
		request["project_id"] = *project
		folder, err := r.hub.nodes.projectPath(nodeID, *project)
		if err != nil {
			return nil, err
		}
		path = &folder
	}
	if path != nil {
		request["cwd"] = *path
	}
	raw, err := r.callNode(nodeID, "agent.session_create", request, sessionCreateTime)
	if err != nil {
		return nil, err
	}
	var created struct {
		SessionID         string          `json:"session_id"`
		NodeID            string          `json:"node_id"`
		ProjectID         *string         `json:"project_id"`
		Cwd               string          `json:"cwd"`
		ConfigOptions     json.RawMessage `json:"config_options,omitempty"`
		AvailableCommands json.RawMessage `json:"available_commands,omitempty"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.SessionID == "" {
		return nil, fmt.Errorf("node %s returned an invalid session: %s", nodeID, raw)
	}
	created.NodeID = nodeID
	session, err := r.hub.DB.EnsureSession(r.life, domain.Session{
		SessionID: created.SessionID, NodeID: nodeID, ProjectID: created.ProjectID, Cwd: &created.Cwd, CreatedAt: domain.Now(),
	})
	if err != nil {
		return nil, err
	}
	if session.NodeID != nodeID {
		return nil, domain.SessionBindingConflict(created.SessionID, session.NodeID, nodeID)
	}
	r.sessionsChanged()
	return created, nil
}

func (r *relay) subscribe(c *client, requestID json.RawMessage, sessionID string, after *string) error {
	c.mu.Lock()
	taken := c.subs[sessionID] != nil
	if !taken {
		c.subs[sessionID] = func() {}
	}
	c.mu.Unlock()
	if taken {
		return domain.AlreadySubscribed(sessionID)
	}
	unsubscribe, err := r.hub.stream.subscribe(r.life, sessionID, after,
		func() { r.answer(c, requestID, map[string]any{"session_id": sessionID, "after_event_id": after}) },
		func(event domain.Event) {
			message, err := protocol.MarshalNotification("hub.event", map[string]any{"event": event})
			if err != nil {
				r.hub.log("encode event %s: %v", event.EventID, err)
				return
			}
			c.enqueue(message)
		})
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		delete(c.subs, sessionID)
		return err
	}
	if c.closed || c.subs[sessionID] == nil {
		// It left while the replay was being read.
		go unsubscribe()
		return nil
	}
	c.subs[sessionID] = unsubscribe
	return nil
}

func (r *relay) prompt(c *client, sessionID string, blocks []any) (any, error) {
	nodeID, err := r.owner(sessionID)
	if err != nil {
		return nil, err
	}
	if err := r.hub.turns.begin(sessionID, c.id); err != nil {
		return nil, err
	}
	r.sessionsChanged()
	defer func() {
		r.hub.turns.end(sessionID)
		r.sessionsChanged()
	}()
	return r.callNode(nodeID, "agent.session_prompt", map[string]any{"session_id": sessionID, "blocks": blocks}, -1)
}

func parsePrompt(check *domain.Check, value any) []any {
	blocks := []any{}
	for index, item := range check.Array(value, "params.blocks") {
		at := fmt.Sprintf("params.blocks[%d]", index)
		record := check.Object(item, at)
		kind := check.Enum(domain.Field(record, "type"), at+".type", []string{"text", "image"})
		if kind == "text" {
			blocks = append(blocks, map[string]any{"type": "text", "text": check.Verbatim(domain.Field(record, "text"), at+".text")})
			continue
		}
		block := map[string]any{
			"type": "image", "data": check.String(domain.Field(record, "data"), at+".data"),
			"mime_type": check.String(domain.Field(record, "mime_type"), at+".mime_type"),
		}
		if name := check.Optional(domain.Field(record, "name"), at+".name"); name != nil {
			block["name"] = *name
		}
		blocks = append(blocks, block)
	}
	if len(blocks) == 0 {
		check.Fail("params.blocks", "must not be empty")
	}
	return blocks
}
