// Package hub keeps and shares what all nodes have in common - the record of the
// sessions, projects, memory and definitions - and joins a GUI and a node that
// cannot reach each other.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/memory"
	"github.com/minetake01/pi-nest/backend/internal/memoryrunner"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/operation"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/record"
	"github.com/minetake01/pi-nest/backend/internal/recorddb"
	"github.com/minetake01/pi-nest/backend/internal/serve"
	"github.com/minetake01/pi-nest/backend/internal/trust"
	"github.com/minetake01/pi-nest/backend/internal/version"
)

type Options struct {
	DB    *recorddb.DB
	Blobs blob.Store
	// Dir holds the access tokens.
	Dir string
	Key *trust.Key
	// Devices is the Hub's copy of the device log. SetupCode admits the first
	// GUI while it is empty.
	Devices   *trust.Store
	SetupCode string
	// Models and Runner are the Hub's own model access and the Memory Runner
	// that uses it.
	Models            *modelhost.Host
	Runner            *memoryrunner.Runner
	Memory            *memory.Store
	Activity          *Activity
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	Logger            func(string)
}

type Hub struct {
	Options
	record      *record.Record
	sockets     *serve.Sockets
	snapshots   blob.Addressed
	tokens      *tokenStore
	pairings    *pairings
	enrolling   sync.Mutex
	definitions *definitionStore
	nodes       *nodeRegistry
	tunnels     *tunnels
	startedAt   string
	// life outlasts any request.
	life context.Context
	stop context.CancelFunc
}

func New(options Options) (*Hub, error) {
	tokens, err := openTokens(options.Dir)
	if err != nil {
		return nil, err
	}
	hub := &Hub{
		Options: options, tokens: tokens, pairings: &pairings{waiting: map[string]*pairing{}},
		snapshots:   blob.Addressed{Store: options.Blobs, Prefix: "snapshots/v2/", ContentType: "application/gzip", Packed: true},
		definitions: newDefinitionStore(options.Blobs),
		nodes:       &nodeRegistry{}, tunnels: newTunnels(), startedAt: domain.Now(),
	}
	hub.life, hub.stop = context.WithCancel(context.Background())
	hub.sockets = serve.NewSockets(options.Devices, serve.Registered(options.Devices), hub, hub.log)
	hub.record = record.New(record.Options{
		DB: options.DB, Snapshot: hub.snapshots.Get, Status: options.Activity.status, Edited: hub.tellOwner,
		Sockets: hub.sockets, Log: hub.log,
	})
	go hub.sweep()
	return hub, nil
}

func (h *Hub) Close() {
	h.stop()
	h.sockets.Close()
	h.record.Close()
	h.tunnels.close()
}

func (h *Hub) log(format string, args ...any) { h.Logger(fmt.Sprintf("[hub] "+format, args...)) }

func everyone(*serve.Client) bool { return true }

func isNode(c *serve.Client) bool { return c.Who.Role == trust.RoleNode }

// projectsChanged also reaches the nodes, which keep the projects for when the
// Hub is away.
func (h *Hub) projectsChanged() { h.sockets.Notify(everyone, "projects.changed", map[string]any{}) }

func (h *Hub) pairingsChanged() {
	h.sockets.Notify(serve.IsGUI, "pairings.changed", map[string]any{})
}

// devicesChanged tells everyone who belongs now and cuts off who no longer does.
func (h *Hub) devicesChanged() {
	registry := h.Devices.Registry()
	h.pairings.forget(func(key string) bool { _, ok := registry.Active(key); return ok })
	h.sockets.Notify(everyone, "devices.changed", map[string]any{"log": registry.Log()})
	h.pairingsChanged()
	h.sockets.CutRevoked()
	h.tunnels.keep(h.belongs)
	h.nodes.keep(func(id string) bool { _, ok := registry.Node(id); return ok })
	h.nodesChanged()
}

// Gone follows the end of a connection.
func (h *Hub) Gone(c *serve.Client) {
	h.record.Gone(c)
	if h.Activity.lost(c.ID) {
		h.record.SessionsChanged()
	}
	if h.nodes.left(c) {
		h.nodesChanged()
	}
}

// Notified takes what a node says one of its sessions is doing.
func (h *Hub) Notified(c *serve.Client, message *protocol.Message) error {
	if !h.nodes.has(c) {
		return nil
	}
	var about struct {
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(message.Params, &about); err != nil {
		return err
	}
	owner, err := h.record.Owner(h.life, about.SessionID)
	if err != nil {
		return err
	}
	if owner != c.Who.NodeID {
		return fmt.Errorf("session %s does not belong to node %s", about.SessionID, c.Who.NodeID)
	}
	switch message.Method {
	case "session.turn_started":
		h.Activity.started(about.SessionID, c.ID)
		if c.Closed() {
			// It was dropped before this message was read.
			h.Activity.lost(c.ID)
		}
	case "session.turn_settled":
		if !h.Activity.settled(about.SessionID) {
			return nil
		}
		h.record.Tell(about.SessionID, message.Method, message.Params)
	case "session.permission_requested":
		h.Activity.asked(about.SessionID, about.RequestID)
	default:
		return serve.Unknown(message.Method)
	}
	h.record.SessionsChanged()
	return nil
}

func (h *Hub) Handle(c *serve.Client, message *protocol.Message) (any, error) {
	params, err := serve.Params(message)
	if err != nil {
		return nil, err
	}
	method := message.Method
	if strings.HasPrefix(method, "node.") {
		if err := c.Who.Require(serve.NodeOnly); err != nil {
			return nil, err
		}
		return h.handleNode(c, method, params)
	}
	if err := c.Who.Require(serve.GUIOnly); err != nil {
		return nil, err
	}
	switch method {
	case "hello":
		return version.Hello(), nil
	case "nodes.list":
		return map[string]any{"nodes": h.nodes.list()}, nil
	case "projects.set_name":
		check := &domain.Check{}
		id := check.String(domain.Field(params, "project_id"), "params.project_id")
		name := check.Prose(domain.Field(params, "name"), "params.name")
		if check.Err != nil {
			return nil, check.Err
		}
		if err := h.DB.SetProjectName(h.life, id, name); err != nil {
			return nil, err
		}
		h.projectsChanged()
		return map[string]any{"ok": true}, nil
	}
	if result, ok, err := h.record.Handle(c, message); ok {
		return result, err
	}
	if result, ok, err := h.handleTokens(method, params); ok {
		return result, err
	}
	if result, ok, err := h.handleMemory(h.life, method, params); ok {
		return result, err
	}
	if result, ok, err := h.handlePairings(c.Who, method, message.Params); ok {
		return result, err
	}
	// The Hub's own sidecar can take minutes to install, like a node's.
	ctx, cancel := context.WithTimeout(h.life, operation.Longest)
	defer cancel()
	result, ok, err := h.handleModels(ctx, method, message.Params)
	if !ok {
		return nil, serve.Unknown(method)
	}
	var known *domain.Error
	if err != nil && !errors.As(err, &known) {
		// These failures explain what a person has to fix, as a node's do.
		return nil, &protocol.RPCError{Code: domain.RPCHubError, Message: err.Error()}
	}
	return result, err
}

// handleModels answers the GUI's requests about the Hub's own models and the
// Memory Runner. ok is false for a method that is something else.
func (h *Hub) handleModels(ctx context.Context, method string, raw json.RawMessage) (result any, ok bool, err error) {
	name, ok := strings.CutPrefix(method, "hub.")
	if !ok {
		return nil, false, nil
	}
	switch name {
	case "models":
		return map[string]any{"models": h.Models.Models(), "connections": h.Models.Connections(false)}, true, nil
	case "settings":
		return h.Models.View(), true, nil
	case "memory_runner":
		return h.Runner.Status(), true, nil
	case "set_memory_runner":
		var settings memoryrunner.Settings
		if err := json.Unmarshal(raw, &settings); err != nil {
			return nil, true, domain.Invalid("params", err.Error())
		}
		if err := h.Runner.Configure(settings); err != nil {
			return nil, true, err
		}
		return h.Runner.Status(), true, nil
	}
	return h.Models.Handle(ctx, name, raw)
}
