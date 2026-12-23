package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/definitions"
	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// openTrust reads who this node is and whom it obeys.
func (r *Runtime) openTrust() error {
	var err error
	if r.devices, err = trust.OpenStore(r.config.StateDir); err != nil {
		return err
	}
	registry := r.devices.Registry()
	if registry == nil {
		return errors.New("この PC はまだ登録されていません。pi-nest-node join <Hub の場所> で登録してください")
	}
	if r.key, err = trust.OpenKey(r.config.StateDir); err != nil {
		return err
	}
	member, ok := registry.Active(r.key.ID())
	if !ok {
		return errRevoked
	}
	// A registered node keeps its name, or a renamed PC would lose its sessions.
	r.config.NodeID, r.config.HubURL = member.Name, r.devices.HubURL()
	r.inbox = trust.NewInbox(r.key)
	return nil
}

var errRevoked = errors.New("この PC の登録は取り消されています")

// handleHubRequest is the only way in for the Hub: it can hand over what a GUI
// signed and nothing else.
func (r *Runtime) handleHubRequest(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "agent.instruct" {
		return nil, fmt.Errorf("Unknown node RPC method: %s", method)
	}
	var params struct {
		Instruction trust.Signed `json:"instruction"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	operation, arguments, err := r.inbox.Accept(r.devices.Registry(), params.Instruction)
	if errors.Is(err, trust.ErrBehind) {
		if err := r.syncDevices(ctx); err != nil {
			return nil, err
		}
		operation, arguments, err = r.inbox.Accept(r.devices.Registry(), params.Instruction)
	}
	var result any
	if err == nil {
		result, err = r.handleRequest(ctx, operation, arguments)
	}
	return r.key.SignAnswer(params.Instruction, result, err)
}

func (r *Runtime) syncDevices(ctx context.Context) error {
	log, err := r.conn.Devices(ctx)
	if err != nil {
		return err
	}
	return r.followDevices(log)
}

func (r *Runtime) followDevices(log []trust.Signed) error {
	if _, err := r.devices.Follow(log); err != nil {
		return err
	}
	if _, ok := r.devices.Registry().Active(r.key.ID()); !ok {
		r.fail(errRevoked)
	}
	return nil
}

// fail ends the node. The first reason is the one that counts.
func (r *Runtime) fail(reason error) {
	select {
	case r.failed <- reason:
	default:
	}
}

// dial gives up on a Hub that no longer knows this node. The announcement of a
// revocation may never arrive: the Hub cuts the connection at the same time,
// and the node may have been offline.
func (r *Runtime) dial(ctx context.Context) (*websocket.Conn, error) {
	ws, err := r.conn.WebSocket(ctx)
	var refused *hubconn.Error
	if errors.As(err, &refused) && refused.Status == http.StatusUnauthorized {
		r.fail(err)
	}
	return ws, err
}

// syncDefinitions installs the skills and MCP servers that a registered GUI
// signed, and reports whether they changed. A Hub that shows others, or older
// ones, leaves the node with those it has.
func (r *Runtime) syncDefinitions(ctx context.Context, always bool) bool {
	var bundle definitions.Bundle
	err := r.conn.JSON(ctx, "GET", "/api/definitions", nil, &bundle)
	if err != nil {
		r.logger(fmt.Sprintf("[node] fetch definitions: %v", err))
		return false
	}
	install := func() error {
		manifest, err := bundle.Open(r.devices.Registry())
		if err != nil {
			return err
		}
		seen := bundle.Seen(manifest)
		if !always && seen == r.devices.Seen() {
			return errUnchanged
		}
		if err := r.devices.Accept(seen); err != nil {
			return err
		}
		skills, err := bundle.Skills(manifest)
		if err != nil {
			return err
		}
		servers, err := bundle.Servers(manifest)
		if err != nil {
			return err
		}
		return definitions.Install(ctx, skills, servers, r.config.StateDir, r.logger)
	}
	if err := install(); err != nil {
		if err != errUnchanged {
			r.logger(fmt.Sprintf("[node] definitions refused: %v", err))
		}
		return false
	}
	return true
}

var errUnchanged = errors.New("unchanged")
