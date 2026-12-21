package runtime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/minetake01/pi-nest/node-go/internal/config"
	"github.com/minetake01/pi-nest/node-go/internal/identity"
	"github.com/minetake01/pi-nest/node-go/internal/protocol"
	"github.com/minetake01/pi-nest/node-go/internal/transport"
)

// Runtime wires the node's persisted identity and Hub transport. Agent
// sessions, model providers and tools join this object in the following
// layers.
type Runtime struct {
	config    config.Config
	identity  *identity.Store
	transport *transport.Transport
	logger    func(string)
}

func New(cfg config.Config, logger func(string)) *Runtime {
	if logger == nil {
		logger = func(string) {}
	}
	return &Runtime{config: cfg, logger: logger}
}

func (r *Runtime) Start(ctx context.Context) error {
	store, err := identity.Open(r.config.StateDir)
	if err != nil {
		return err
	}
	r.identity = store

	wsURL, err := r.config.WebSocketURL()
	if err != nil {
		return err
	}

	tr, err := transport.New(transport.Options{
		URL:    wsURL,
		Token:  r.config.HubToken,
		NodeID: r.config.NodeID,
		HostOS: r.config.HostOS,
		NextEpoch: func() (uint64, error) {
			return r.identity.NextEpoch()
		},
		GetProjects: func(context.Context) ([]transport.Project, error) {
			return []transport.Project{}, nil
		},
		GetConfig: func() transport.RuntimeConfig {
			return transport.RuntimeConfig{
				ApprovalMode: string(r.config.ApprovalMode),
				GuardAllow:   []string{},
			}
		},
		OnRequest: r.handleRequest,
		Logger:    r.logger,
	})
	if err != nil {
		return err
	}
	r.transport = tr
	if err := tr.Start(ctx); err != nil {
		return err
	}
	return nil
}

func (r *Runtime) Stop() {
	if r.transport != nil {
		r.transport.Stop()
	}
}

func (r *Runtime) handleRequest(
	_ context.Context,
	method string,
	_ json.RawMessage,
) (any, error) {
	return nil, protocol.NewMethodNotFound(method)
}

func (r *Runtime) String() string {
	return fmt.Sprintf("node %s (%s)", r.config.NodeID, r.config.HostOS)
}
