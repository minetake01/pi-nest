package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/operation"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/serve"
	"github.com/minetake01/pi-nest/backend/internal/trust"
	"github.com/minetake01/pi-nest/backend/internal/version"
)

// The node answers GUIs about its own sessions and nothing else. What all PCs
// share is asked of the Hub.

const usualTimeout = 30 * time.Second

// guiHandler serves the GUIs that connect to the node.
func (r *Runtime) guiHandler() http.Handler {
	mux := serve.Mux(r.record.Routes(), r.onlyGUIs(), r.log)
	mux.HandleFunc("/ws", r.sockets.Upgrade)
	return mux
}

func (r *Runtime) onlyGUIs() serve.Authenticator {
	return serve.Only(serve.GUIOnly, serve.Registered(r.devices))
}

func (r *Runtime) log(format string, args ...any) { r.logger(fmt.Sprintf("[node] "+format, args...)) }

func (r *Runtime) Gone(c *serve.Client) { r.record.Gone(c) }

func (r *Runtime) Notified(_ *serve.Client, message *protocol.Message) error {
	return serve.Unknown(message.Method)
}

func (r *Runtime) Handle(c *serve.Client, message *protocol.Message) (any, error) {
	if result, ok, err := r.record.Handle(c, message); ok {
		return result, err
	}
	switch message.Method {
	case "hello":
		return version.Hello(), nil
	case "nodes.list":
		nodes, err := r.listNodes()
		return map[string]any{"nodes": nodes}, err
	case "permissions.list":
		return map[string]any{"permissions": r.waitingPermissions()}, nil
	case "nodes.instruct":
		var body struct {
			Instruction trust.Signed `json:"instruction"`
		}
		if err := json.Unmarshal(message.Params, &body); err != nil {
			return nil, domain.Invalid("params", err.Error())
		}
		if body.Instruction.Signer != c.Who.Key {
			return nil, domain.Forbidden("The instruction is signed by another device")
		}
		return r.obey(body.Instruction)
	case "node_record.sync":
		return r.syncState(context.Background())
	case "devices.follow":
		var body struct {
			Log []trust.Signed `json:"log"`
		}
		if err := json.Unmarshal(message.Params, &body); err != nil {
			return nil, domain.Invalid("params", err.Error())
		}
		return map[string]any{"ok": true}, r.followDevices(body.Log)
	}
	return nil, serve.Unknown(message.Method)
}

func (r *Runtime) listNodes() ([]domain.ListedNode, error) {
	status, err := r.nodeStatus(context.Background())
	return []domain.ListedNode{{NodeStatus: status, Online: true}}, err
}

// publishStatus tells the GUIs at once and the Hub when it is there: a
// registration carries the same.
func (r *Runtime) publishStatus() error {
	nodes, err := r.listNodes()
	if err != nil {
		return err
	}
	r.sockets.Notify(serve.IsGUI, "nodes.changed", map[string]any{"nodes": nodes})
	raise(r.statusChanged)
	return nil
}

// obey carries out what a GUI signed and signs the answer. It is the only way in.
func (r *Runtime) obey(instruction trust.Signed) (trust.Signed, error) {
	method, params, err := r.inbox.Accept(r.devices.Registry(), instruction)
	if errors.Is(err, trust.ErrBehind) {
		ctx, cancel := context.WithTimeout(context.Background(), hubQuery)
		if err = r.syncDevices(ctx); err == nil {
			method, params, err = r.inbox.Accept(r.devices.Registry(), instruction)
		}
		cancel()
	}
	var result any
	if err == nil {
		result, err = r.carryOut(method, params)
	}
	return r.key.SignAnswer(instruction, result, err)
}

func (r *Runtime) carryOut(method string, params json.RawMessage) (any, error) {
	about, known := operation.All[method]
	if !known {
		return nil, serve.Unknown(method)
	}
	timeout := about.Timeout
	if timeout == 0 {
		timeout = usualTimeout
	}
	result, err := within(timeout, func() (any, error) { return r.handleRequest(context.Background(), method, params) })
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("ノード %s が時間内に応答しませんでした（%s）", r.config.NodeID, method)
	}
	return result, err
}

// within answers in time, or without a limit when timeout is negative. The work
// itself goes on, also after the GUI that asked left.
func within(timeout time.Duration, work func() (any, error)) (any, error) {
	if timeout < 0 {
		return work()
	}
	type outcome struct {
		result any
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := work()
		done <- outcome{result, err}
	}()
	select {
	case outcome := <-done:
		return outcome.result, outcome.err
	case <-time.After(timeout):
		return nil, context.DeadlineExceeded
	}
}
