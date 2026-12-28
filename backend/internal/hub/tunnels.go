package hub

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/trust"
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

func (c *call) becomeTunnel() (*tunnelEnd, error) {
	conn, buffered, err := http.NewResponseController(c.w).Hijack()
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+hubconn.TunnelProtocol+"\r\n\r\n"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &tunnelEnd{Conn: conn, reader: buffered.Reader}, nil
}

func (c *call) wantsTunnel() error {
	if c.Header.Get("Upgrade") != hubconn.TunnelProtocol {
		return badQuery("this route needs Upgrade: %s", hubconn.TunnelProtocol)
	}
	return nil
}

func (h *Hub) belongs(key string) bool {
	_, ok := h.Devices.Registry().Active(key)
	return ok
}

// getTunnel answers a GUI once the node has come too.
func (h *Hub) getTunnel(c *call) error {
	if err := c.wantsTunnel(); err != nil {
		return err
	}
	member, ok := h.Devices.Registry().Active(c.query.Get("node"))
	if !ok || member.Role != trust.RoleNode {
		return badQuery("node is not the key of a registered node")
	}
	id, err := domain.NewUUIDv7()
	if err != nil {
		return err
	}
	made := &tunnel{gui: c.who.key, node: member.Key, attached: make(chan *tunnelEnd, 1)}
	h.tunnels.mu.Lock()
	h.tunnels.waiting[id] = made
	h.tunnels.mu.Unlock()
	if !h.relay.tellNode(member.Name, "tunnel.open", map[string]any{"id": id}) {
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
	own, err := c.becomeTunnel()
	if err != nil {
		_ = end.Close()
		return err
	}
	made.ends = [2]*tunnelEnd{own, end}
	h.tunnels.carry(made, h.belongs)
	return nil
}

func (h *Hub) attachTunnel(c *call) error {
	if err := c.wantsTunnel(); err != nil {
		return err
	}
	waiting := h.tunnels.take(c.PathValue("id"), c.who.key)
	if waiting == nil {
		return domain.HTTPError(404, "tunnel_not_found", "Nobody waits for this tunnel")
	}
	end, err := c.becomeTunnel()
	waiting.attached <- end
	return err
}
