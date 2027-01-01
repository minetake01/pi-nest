package hub

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/conn"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/serve"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

const tunnelWait = 10 * time.Second

// tunnels join a GUI and a node that cannot reach each other directly. The Hub
// passes on bytes it cannot read.
type tunnels struct {
	mu sync.Mutex
	// waiting are those whose node was told but has not come yet.
	waiting map[string]*tunnel
	open    map[*tunnel]bool
	closed  bool
}

type tunnel struct {
	gui, node string
	// attached gets the node's end, or nil if that failed.
	attached chan *tunnelEnd
	ends     [2]*tunnelEnd
}

type tunnelEnd struct {
	net.Conn
	reader *bufio.Reader
}

func newTunnels() *tunnels {
	return &tunnels{waiting: map[string]*tunnel{}, open: map[*tunnel]bool{}}
}

// take removes a waiting tunnel, so that only one side can go on with it.
func (t *tunnels) take(id, node string) *tunnel {
	t.mu.Lock()
	defer t.mu.Unlock()
	found := t.waiting[id]
	if found == nil || found.node != node {
		return nil
	}
	delete(t.waiting, id)
	return found
}

func (t *tunnel) cut() {
	for _, end := range t.ends {
		_ = end.Close()
	}
}

// keep cuts the tunnels of devices that no longer belong.
func (t *tunnels) keep(belongs func(key string) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for tunnel := range t.open {
		if !belongs(tunnel.gui) || !belongs(tunnel.node) {
			tunnel.cut()
		}
	}
}

func (t *tunnels) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	for tunnel := range t.open {
		tunnel.cut()
	}
}

// carry passes bytes on until either end is gone.
func (t *tunnels) carry(tunnel *tunnel, belongs func(key string) bool) {
	defer tunnel.cut()
	t.mu.Lock()
	// It may have been revoked, or the Hub closed, while the ends met.
	refused := t.closed || !belongs(tunnel.gui) || !belongs(tunnel.node)
	if !refused {
		t.open[tunnel] = true
	}
	t.mu.Unlock()
	if refused {
		return
	}
	ended := make(chan struct{}, 2)
	pass := func(to, from *tunnelEnd) {
		_, _ = io.Copy(to.Conn, from.reader)
		ended <- struct{}{}
	}
	go pass(tunnel.ends[0], tunnel.ends[1])
	go pass(tunnel.ends[1], tunnel.ends[0])
	<-ended
	tunnel.cut()
	<-ended
	t.mu.Lock()
	delete(t.open, tunnel)
	t.mu.Unlock()
}

func becomeTunnel(c *serve.Call) (*tunnelEnd, error) {
	raw, buffered, err := http.NewResponseController(c.W).Hijack()
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(raw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+conn.TunnelProtocol+"\r\n\r\n"); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return &tunnelEnd{Conn: raw, reader: buffered.Reader}, nil
}

func wantsTunnel(c *serve.Call) error {
	if c.Header.Get("Upgrade") != conn.TunnelProtocol {
		return serve.BadQuery("this route needs Upgrade: %s", conn.TunnelProtocol)
	}
	return nil
}

func (h *Hub) belongs(key string) bool {
	_, ok := h.Devices.Registry().Active(key)
	return ok
}

// getTunnel answers a GUI once the node has come too.
func (h *Hub) getTunnel(c *serve.Call) error {
	if err := wantsTunnel(c); err != nil {
		return err
	}
	member, ok := h.Devices.Registry().Active(c.Query("node"))
	if !ok || member.Role != trust.RoleNode {
		return serve.BadQuery("node is not the key of a registered node")
	}
	id, err := domain.NewUUIDv7()
	if err != nil {
		return err
	}
	made := &tunnel{gui: c.Who.Key, node: member.Key, attached: make(chan *tunnelEnd, 1)}
	h.tunnels.mu.Lock()
	h.tunnels.waiting[id] = made
	h.tunnels.mu.Unlock()
	if !h.tellNode(member.Name, "tunnel.open", map[string]any{"id": id}) {
		h.tunnels.take(id, member.Key)
		return domain.NodeNotFound(member.Name)
	}
	ctx, cancel := context.WithTimeout(c.Context(), tunnelWait)
	defer cancel()
	var end *tunnelEnd
	select {
	case end = <-made.attached:
	case <-ctx.Done():
		if h.tunnels.take(id, member.Key) == nil {
			// The node is just coming.
			end = <-made.attached
		}
	}
	if end == nil {
		return domain.NodeDisconnected(member.Name)
	}
	own, err := becomeTunnel(c)
	if err != nil {
		_ = end.Close()
		return err
	}
	made.ends = [2]*tunnelEnd{own, end}
	h.tunnels.carry(made, h.belongs)
	return nil
}

func (h *Hub) attachTunnel(c *serve.Call) error {
	if err := wantsTunnel(c); err != nil {
		return err
	}
	waiting := h.tunnels.take(c.PathValue("id"), c.Who.Key)
	if waiting == nil {
		return domain.HTTPError(404, "tunnel_not_found", "Nobody waits for this tunnel")
	}
	end, err := becomeTunnel(c)
	waiting.attached <- end
	return err
}
