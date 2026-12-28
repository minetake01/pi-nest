package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// The node answers GUIs over connections of its own and over tunnels through the
// Hub, with the same handler: whoever connects has to hold the key of a
// registered GUI.

const (
	maxAddresses  = 16
	addressCheck  = 30 * time.Second
	tunnelTimeout = 15 * time.Second
)

// listen takes one address for the GUI of this PC, which nothing can get in the
// way of, and one for those of others. Without the latter the tunnels remain.
func (r *Runtime) listen() error {
	own, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen for the GUI of this PC: %w", err)
	}
	r.ownListener, r.tunnels = own, newTunnelListener(own.Addr())
	at := func(port int) string { return net.JoinHostPort(r.config.ListenHost, strconv.Itoa(port)) }
	r.listener, err = net.Listen("tcp", at(r.config.ListenPort))
	if err != nil && r.config.ListenPort != 0 {
		// Another node of this PC may have the port. The Hub tells the GUIs which
		// one it is, so any will do.
		r.logger(fmt.Sprintf("[node] port %d cannot be used, taking a free one: %v", r.config.ListenPort, err))
		r.listener, err = net.Listen("tcp", at(0))
	}
	if err != nil {
		r.listener = nil
		r.logger(fmt.Sprintf("[node] other PCs can reach this node only through the Hub: %v", err))
	}
	return nil
}

func (r *Runtime) serve() error {
	tlsConfig, err := r.key.ServerTLS()
	if err != nil {
		return err
	}
	// A WebSocket needs HTTP/1.
	var http1 http.Protocols
	http1.SetHTTP1(true)
	r.server = &http.Server{Handler: r.record.NodeHandler(), ReadHeaderTimeout: 30 * time.Second, TLSConfig: tlsConfig, Protocols: &http1}
	listeners := []net.Listener{r.ownListener, r.tunnels}
	if r.listener != nil {
		listeners = append(listeners, r.listener)
	}
	for _, listener := range listeners {
		go func() {
			if err := r.server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
				r.fail(fmt.Errorf("the node no longer answers GUIs: %w", err))
			}
		}()
	}
	// The GUI of this PC needs nobody to tell it.
	return trust.WriteEndpoint(r.config.StateDir, "https://"+r.ownListener.Addr().String())
}

// addresses are where GUIs of other PCs can try to reach this node.
func (r *Runtime) addresses() []string {
	if r.listener == nil {
		return []string{}
	}
	at := r.listener.Addr().(*net.TCPAddr)
	found := []string{}
	add := func(ip net.IP) {
		if ip.IsGlobalUnicast() && !ip.IsLoopback() {
			found = append(found, net.JoinHostPort(ip.String(), strconv.Itoa(at.Port)))
		}
	}
	if !at.IP.IsUnspecified() {
		add(at.IP)
		return found
	}
	all, err := net.InterfaceAddrs()
	if err != nil {
		r.logger(fmt.Sprintf("[node] read the addresses of this PC: %v", err))
	}
	for _, address := range all {
		if network, ok := address.(*net.IPNet); ok && (at.IP.To4() == nil || network.IP.To4() != nil) {
			add(network.IP)
		}
	}
	slices.Sort(found)
	return found[:min(len(found), maxAddresses)]
}

// followAddresses tells when this PC moves to another network.
func (r *Runtime) followAddresses(ctx context.Context) {
	known := r.addresses()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(addressCheck):
		}
		if now := r.addresses(); !slices.Equal(now, known) {
			known = now
			if err := r.publishStatus(ctx); err != nil {
				r.logger(fmt.Sprintf("[node] publish addresses: %v", err))
			}
		}
	}
}

// openTunnel takes the node's end of a tunnel that a GUI asked the Hub for.
func (r *Runtime) openTunnel(raw json.RawMessage) {
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), tunnelTimeout)
	defer cancel()
	conn, err := r.client.Attach(ctx, body.ID)
	if err != nil {
		r.logger(fmt.Sprintf("[node] tunnel: %v", err))
		return
	}
	r.tunnels.offer(conn)
}

// tunnelListener accepts the connections that come through the Hub.
type tunnelListener struct {
	address net.Addr
	conns   chan net.Conn
	closed  chan struct{}
	once    sync.Once
}

func newTunnelListener(address net.Addr) *tunnelListener {
	return &tunnelListener{address: address, conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *tunnelListener) offer(conn net.Conn) {
	select {
	case l.conns <- conn:
	case <-l.closed:
		_ = conn.Close()
	}
}

func (l *tunnelListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *tunnelListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *tunnelListener) Addr() net.Addr { return l.address }
