package guilink

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/atomicfile"
	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// The GUI keeps a connection to every registered node: directly where it gets
// through, and else by a tunnel through the Hub. Both end at the node's key, so
// what travels is the same.

const (
	ownRetry = 300 * time.Millisecond
	minRetry = time.Second
	maxRetry = 15 * time.Second
	// directHead is what a direct connection gets before the tunnel is tried.
	directHead = 1500 * time.Millisecond
	// A tunnel gives way to a direct connection once there is one.
	directTimeout  = 5 * time.Second
	minDirectRetry = 30 * time.Second
	maxDirectRetry = 10 * time.Minute
)

var (
	errAway  = errors.New("the node cannot be reached")
	errNoHub = errors.New("Hub に接続していないため、この操作はできません")
)

type peer struct {
	node trust.Member
	life context.Context
	end  context.CancelFunc
	// wake asks for another try at once.
	wake chan struct{}
	// session and number are guarded by the Link's mu. The number tells one
	// connection from the next.
	session *session
	number  int
}

// place is what the Hub last said of a node.
type place struct {
	Online    bool     `json:"online"`
	Run       string   `json:"run"`
	Addresses []string `json:"addresses"`
}

func placesPath(dir string) string { return filepath.Join(dir, "node-addresses.json") }

// readPlaces returns the addresses from earlier runs, by the node's key. They
// only help to find a node, so a damaged file counts as none.
func readPlaces(dir string) map[string][]string {
	known := map[string][]string{}
	if raw, err := os.ReadFile(placesPath(dir)); err == nil {
		if json.Unmarshal(raw, &known) != nil || known == nil {
			return map[string][]string{}
		}
	}
	return known
}

// learnPlaces takes the Hub's list of nodes and wakes those that moved.
func (l *Link) learnPlaces(raw json.RawMessage) {
	var body struct {
		Nodes []struct {
			NodeID string `json:"node_id"`
			place
		} `json:"nodes"`
	}
	registry := l.store.Registry()
	if json.Unmarshal(raw, &body) != nil || registry == nil {
		return
	}
	moved := false
	l.mu.Lock()
	for _, item := range body.Nodes {
		node, ok := registry.Node(item.NodeID)
		if !ok {
			continue
		}
		before := l.places[node.Key]
		l.places[node.Key] = item.place
		// A node that names no address may still be where it was.
		if len(item.Addresses) > 0 && !slices.Equal(l.addresses[node.Key], item.Addresses) {
			l.addresses[node.Key] = item.Addresses
			moved = true
		}
		same := before.Online == item.Online && before.Run == item.Run && slices.Equal(before.Addresses, item.Addresses)
		if p := l.peers[node.Key]; p != nil && !same {
			raise(p.wake)
		}
	}
	addresses := maps.Clone(l.addresses)
	l.mu.Unlock()
	if moved {
		if err := atomicfile.WriteJSON(placesPath(l.Dir), addresses); err != nil {
			l.emit("problem", err.Error())
		}
	}
}

func raise(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

// followNodes keeps a connection to each node that is registered now.
func (l *Link) followNodes() {
	registry := l.store.Registry()
	if registry == nil {
		return
	}
	closing := []*session{}
	l.mu.Lock()
	if l.life.Err() == nil && l.key != nil {
		for _, member := range registry.Members() {
			if member.Role != trust.RoleNode || member.Revoked || l.peers[member.Key] != nil {
				continue
			}
			p := &peer{node: member, wake: make(chan struct{}, 1)}
			p.life, p.end = context.WithCancel(l.life)
			l.peers[member.Key] = p
			go l.keep(p, l.key)
		}
	}
	for key, p := range l.peers {
		if _, ok := registry.Active(key); !ok {
			closing = append(closing, l.forget(p)...)
		}
	}
	l.mu.Unlock()
	for _, s := range closing {
		s.close()
	}
	if len(closing) > 0 {
		l.tellLinks()
	}
}

// forget ends a peer and returns what the caller has to close once it let go of
// l.mu, which it holds.
func (l *Link) forget(p *peer) []*session {
	delete(l.peers, p.node.Key)
	p.end()
	s := p.session
	p.session = nil
	if s == nil {
		return nil
	}
	return []*session{s}
}

func (l *Link) wakePeers() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.peers {
		raise(p.wake)
	}
}

func (l *Link) isOwn(p *peer) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ownNode.Key == p.node.Key
}

func (l *Link) sessionOf(p *peer) *session {
	l.mu.Lock()
	defer l.mu.Unlock()
	return p.session
}

// keep connects to one node whenever it can be reached.
func (l *Link) keep(p *peer, key *trust.Key) {
	retry, direct := minRetry, minDirectRetry
	for p.life.Err() == nil {
		own := l.isOwn(p)
		s := l.sessionOf(p)
		if s == nil {
			made, err := l.reach(p, key, own)
			if err == nil && l.take(p, nil, made) {
				retry, direct = minRetry, minDirectRetry
				continue
			}
			wait := retry
			if own {
				// It starts after the GUI, and can be started again.
				wait = ownRetry
			}
			select {
			case <-p.life.Done():
			case <-p.wake:
				retry = minRetry
			case <-time.After(wait):
				retry = min(2*retry, maxRetry)
			}
			continue
		}
		var again <-chan time.Time
		if s.tunnel {
			again = time.After(direct)
		}
		select {
		case <-p.life.Done():
			return
		case <-s.life.Done():
			continue
		case <-p.wake:
			direct = minDirectRetry
		case <-again:
			direct = min(2*direct, maxDirectRetry)
		}
		// A connection that is waited on stays: the answer comes over it.
		if s.tunnel && s.idle() {
			if made, err := l.reachDirectly(p, key, directTimeout); err == nil {
				l.take(p, s, made)
			}
		}
	}
}

// take puts a new connection in the place of the given one.
func (l *Link) take(p *peer, before, made *session) bool {
	l.mu.Lock()
	current := p.life.Err() == nil && p.session == before && made.life.Err() == nil && (before == nil || before.idle())
	if current {
		l.connections++
		p.session, p.number = made, l.connections
	}
	l.mu.Unlock()
	if !current {
		made.close()
		return false
	}
	go l.watch(made)
	l.tellLinks()
	if before != nil {
		go p.drain(before)
	}
	return true
}

// drain closes a connection that was replaced, once those who had just taken it
// up are done with it.
func (p *peer) drain(s *session) {
	defer s.close()
	for {
		select {
		case <-p.life.Done():
			return
		case <-s.life.Done():
			return
		case <-time.After(2 * time.Second):
		}
		if s.idle() {
			return
		}
	}
}

func (l *Link) reach(p *peer, key *trust.Key, own bool) (*session, error) {
	if own {
		address, err := trust.ReadEndpoint(l.NodeDir)
		if err != nil {
			return nil, err
		}
		client, err := hubconn.Dial(key, address, p.node.Key)
		if err != nil {
			return nil, err
		}
		return l.greet(p, client, false)
	}
	if s, err := l.reachDirectly(p, key, directHead); err == nil {
		return s, nil
	}
	l.mu.Lock()
	online := l.session != nil && l.places[p.node.Key].Online
	l.mu.Unlock()
	if !online {
		return nil, errAway
	}
	client, err := hubconn.Through(key, p.node.Key, func(ctx context.Context) (net.Conn, error) {
		hub, err := l.connected()
		if err != nil {
			return nil, err
		}
		return hub.client.Tunnel(ctx, p.node.Key)
	})
	if err != nil {
		return nil, err
	}
	return l.greet(p, client, true)
}

// reachDirectly tries all known addresses at once: a PC can be in several
// networks. Whoever answers has to hold the key of the node.
func (l *Link) reachDirectly(p *peer, key *trust.Key, timeout time.Duration) (*session, error) {
	l.mu.Lock()
	addresses := slices.Clone(l.addresses[p.node.Key])
	l.mu.Unlock()
	if len(addresses) == 0 {
		return nil, errAway
	}
	ctx, cancel := context.WithTimeout(p.life, timeout)
	defer cancel()
	type answer struct {
		client *hubconn.Client
		ws     *websocket.Conn
	}
	answers := make(chan answer, len(addresses))
	for _, address := range addresses {
		go func() {
			client, err := hubconn.Dial(key, "https://"+address, p.node.Key)
			if err != nil {
				answers <- answer{}
				return
			}
			ws, err := client.WebSocket(ctx)
			if err != nil {
				client.HTTP().CloseIdleConnections()
				answers <- answer{}
				return
			}
			answers <- answer{client, ws}
		}()
	}
	for left := len(addresses); left > 0; left-- {
		first := <-answers
		if first.ws == nil {
			continue
		}
		go func() {
			for range left - 1 {
				if late := <-answers; late.ws != nil {
					_ = late.ws.Close()
				}
			}
		}()
		return l.meet(p, first.client, first.ws, false)
	}
	return nil, errAway
}

func (l *Link) greet(p *peer, client *hubconn.Client, tunnel bool) (*session, error) {
	ctx, cancel := context.WithTimeout(p.life, pingTimeout)
	defer cancel()
	ws, err := client.WebSocket(ctx)
	if err != nil {
		client.HTTP().CloseIdleConnections()
		return nil, err
	}
	return l.meet(p, client, ws, tunnel)
}

// meet reads what the node has before others use the connection.
func (l *Link) meet(p *peer, client *hubconn.Client, ws *websocket.Conn, tunnel bool) (*session, error) {
	ctx, cancel := context.WithTimeout(p.life, pingTimeout)
	defer cancel()
	s := newSession(client, ws)
	s.node, s.tunnel = p.node.Name, tunnel
	go l.read(s)
	for _, method := range []string{"nodes.list", "sessions.list"} {
		if _, err := l.ask(ctx, s, method, listAll); err != nil {
			s.close()
			return nil, err
		}
	}
	l.shareDevices(s)
	return s, nil
}

// shareDevices hands a node the device log, which it may not have got from the
// Hub. A node that knows more keeps what it has.
func (l *Link) shareDevices(s *session) {
	ctx, cancel := context.WithTimeout(s.life, pingTimeout)
	defer cancel()
	_, _ = s.call(ctx, "devices.follow", map[string]any{"log": l.store.Registry().Log()})
}

// nodes are the connections to nodes, the one of this PC first.
func (l *Link) nodes() []*session {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := []*session{}
	for key, p := range l.peers {
		switch {
		case p.session == nil:
		case key == l.ownNode.Key:
			result = slices.Insert(result, 0, p.session)
		default:
			result = append(result, p.session)
		}
	}
	return result
}

func (l *Link) hub() *session {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.session
}

// node is nil while there is no connection to it.
func (l *Link) node(name string) *session {
	for _, s := range l.nodes() {
		if s.node == name {
			return s
		}
	}
	return nil
}

// tellLinks says which connections there are now.
func (l *Link) tellLinks() {
	l.mu.Lock()
	nodes := map[string]int{}
	for _, p := range l.peers {
		if p.session != nil {
			nodes[p.node.Name] = p.number
		}
	}
	hub := l.session != nil
	l.mu.Unlock()
	l.emit("links", map[string]any{"hub": hub, "nodes": nodes})
}

// canStay says whether there may be work without the Hub. The caller holds l.mu.
func (l *Link) canStay() bool {
	return l.ownNode.Key != "" || len(l.addresses) > 0 || slices.ContainsFunc(slices.Collect(maps.Values(l.peers)), func(p *peer) bool { return p.session != nil })
}
