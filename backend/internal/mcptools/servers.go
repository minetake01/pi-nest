package mcptools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

func serversPath(stateDir string) string { return filepath.Join(stateDir, "mcp-servers.json") }

// SaveServers writes which servers the node connects to.
func SaveServers(stateDir string, servers []ServerConfig) error {
	return atomicfile.WriteJSON(serversPath(stateDir), servers)
}

// Servers are the connections of a node, whose tools are in its toolbox.
type Servers struct {
	path    string
	toolbox *tools.Registry
	log     func(string)

	mu          sync.Mutex
	saved       []byte
	connections []*Connection
	names       []string
}

func NewServers(stateDir string, toolbox *tools.Registry, log func(string)) *Servers {
	return &Servers{path: serversPath(stateDir), toolbox: toolbox, log: log}
}

// Follow connects to the saved servers when they are others than before.
func (s *Servers) Follow(ctx context.Context) { s.connect(ctx, false) }

// Restart connects anew in any case: the files of a server may have changed. The
// next model request sees the new tools; a running tool call is not interrupted.
func (s *Servers) Restart(ctx context.Context) { s.connect(ctx, true) }

func (s *Servers) connect(ctx context.Context, always bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := os.ReadFile(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log(fmt.Sprintf("[node] read MCP server definitions: %v", err))
		return
	}
	if !always && bytes.Equal(saved, s.saved) {
		return
	}
	servers := []ServerConfig{}
	if len(saved) > 0 {
		if err := json.Unmarshal(saved, &servers); err != nil {
			s.log(fmt.Sprintf("[node] parse MCP server definitions: %v", err))
			return
		}
	}
	s.drop()
	s.saved = saved
	for _, server := range servers {
		// One that does not start must not take the whole node down.
		if err := s.add(ctx, server); err != nil {
			s.log(fmt.Sprintf("[node] MCP server %s unavailable: %v", server.Server, err))
		}
	}
}

func (s *Servers) add(ctx context.Context, server ServerConfig) error {
	connection, err := Connect(ctx, server, nil)
	if err != nil {
		return err
	}
	adapters, err := connection.ToolAdapters(ctx)
	if err != nil {
		_ = connection.Close()
		return err
	}
	for _, adapter := range adapters {
		s.toolbox.Register(adapter)
		s.names = append(s.names, adapter.Name())
	}
	s.connections = append(s.connections, connection)
	s.log(fmt.Sprintf("[node] MCP server %s: %d tools", server.Server, len(adapters)))
	return nil
}

func (s *Servers) drop() {
	for _, connection := range s.connections {
		_ = connection.Close()
	}
	for _, name := range s.names {
		s.toolbox.Remove(name)
	}
	s.connections, s.names = nil, nil
}

func (s *Servers) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drop()
}
