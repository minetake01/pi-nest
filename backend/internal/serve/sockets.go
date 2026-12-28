package serve

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const (
	maxMessageBytes  = 16 << 20
	socketWriteLimit = 30 * time.Second

	// CloseRevoked is told to a device that no longer belongs.
	CloseRevoked = 4003
)

// Handler is what the Hub and a node do with the messages of a device.
type Handler interface {
	// Handle answers a request. Without a result and an error it has answered, or
	// will, by itself.
	Handle(c *Client, message *protocol.Message) (any, error)
	// Notified gets the notifications of one client in their order.
	Notified(c *Client, message *protocol.Message) error
	// Gone follows the end of a connection, once.
	Gone(c *Client)
}

// Client is one socket. Messages are queued and written by one goroutine, so a
// slow reader never holds up whoever tells it something.
type Client struct {
	ID  string
	Who Principal
	ws  *websocket.Conn

	mu       sync.Mutex
	lastSeen time.Time
	queue    [][]byte
	closed   bool
	wake     chan struct{}
	gone     chan struct{}
}

// Sockets are the devices that are connected now.
type Sockets struct {
	devices      *trust.Store
	authenticate Authenticator
	handler      Handler
	log          Logger
	upgrader     websocket.Upgrader

	mu      sync.Mutex
	clients map[*Client]bool
}

func NewSockets(devices *trust.Store, authenticate Authenticator, handler Handler, log Logger) *Sockets {
	return &Sockets{
		devices: devices, authenticate: authenticate, handler: handler, log: log, clients: map[*Client]bool{},
		// The device key authenticates the socket, and no browser page has it.
		upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
	}
}

func (s *Sockets) Close() {
	for _, c := range s.all() {
		s.Cut(c, websocket.CloseGoingAway, "Shutting down")
	}
}

func (s *Sockets) all() []*Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	clients := make([]*Client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	return clients
}

func (s *Sockets) belongs(c *Client) bool {
	_, ok := s.devices.Registry().Active(c.Who.Key)
	return ok
}

// Upgrade serves one device until its connection ends.
func (s *Sockets) Upgrade(w http.ResponseWriter, request *http.Request) {
	who, err := s.authenticate(request)
	if err != nil {
		sendError(w, err, s.log)
		return
	}
	id, err := domain.NewUUIDv7()
	if err != nil {
		sendError(w, err, s.log)
		return
	}
	ws, err := s.upgrader.Upgrade(w, request, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(maxMessageBytes)
	c := &Client{ID: id, Who: who, ws: ws, lastSeen: time.Now(), wake: make(chan struct{}, 1), gone: make(chan struct{})}
	s.mu.Lock()
	s.clients[c] = true
	s.mu.Unlock()
	if !s.belongs(c) {
		// Revoked while it connected.
		s.drop(c)
		_ = ws.Close()
		return
	}
	go c.write()
	s.read(c)
	s.drop(c)
}

func (s *Sockets) drop(c *Client) {
	s.mu.Lock()
	known := s.clients[c]
	delete(s.clients, c)
	s.mu.Unlock()
	if !known {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	close(c.gone)
	s.handler.Gone(c)
}

// Cut ends a connection and says why.
func (s *Sockets) Cut(c *Client, code int, reason string) {
	_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	s.drop(c)
}

// CutRevoked ends the connections of the devices that no longer belong.
func (s *Sockets) CutRevoked() {
	for _, c := range s.all() {
		if !s.belongs(c) {
			s.Cut(c, CloseRevoked, "Device revoked")
		}
	}
}

func IsGUI(c *Client) bool { return c.Who.Role == trust.RoleGUI }

// Notify tells something to the clients that want it.
func (s *Sockets) Notify(wants func(*Client) bool, method string, params any) {
	message, err := protocol.MarshalNotification(method, params)
	if err != nil {
		s.log("encode %s: %v", method, err)
		return
	}
	for _, c := range s.all() {
		if wants(c) {
			c.enqueue(message)
		}
	}
}

// Tell is Notify for one client.
func (s *Sockets) Tell(c *Client, method string, params any) {
	message, err := protocol.MarshalNotification(method, params)
	if err != nil {
		s.log("encode %s: %v", method, err)
		return
	}
	c.enqueue(message)
}

func (c *Client) enqueue(message []byte) {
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

func (c *Client) Closed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// Silent is how long the client has said nothing.
func (c *Client) Silent() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.lastSeen)
}

func (c *Client) write() {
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

func (s *Sockets) read(c *Client) {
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
			s.fail(c, null, &domain.Error{RPC: domain.RPCParseError, Message: "Invalid JSON"})
			continue
		}
		message, err := protocol.Parse(data)
		if err != nil {
			s.fail(c, null, &domain.Error{RPC: domain.RPCInvalidRequest, Message: err.Error()})
			continue
		}
		switch {
		case message.IsRequest():
			go func() {
				result, err := s.handler.Handle(c, message)
				if err != nil {
					s.fail(c, message.ID, err)
				} else if result != nil {
					s.Answer(c, message.ID, result)
				}
			}()
		case message.IsNotification():
			// In place, so that they keep their order.
			if err := s.handler.Notified(c, message); err != nil {
				s.log("notification %s failed: %v", message.Method, err)
			}
		case message.IsResponse():
			// Nothing is asked of a device.
		default:
			s.fail(c, null, &domain.Error{RPC: domain.RPCInvalidRequest, Message: "a JSON-RPC message needs a method or an id"})
		}
	}
}

// Answer sends the result of a request.
func (s *Sockets) Answer(c *Client, id json.RawMessage, result any) {
	message, err := protocol.MarshalResult(id, result)
	if err != nil {
		s.fail(c, id, err)
		return
	}
	c.enqueue(message)
}

func (s *Sockets) fail(c *Client, id json.RawMessage, err error) {
	rpc := &protocol.RPCError{Code: domain.RPCInternalError, Message: "Internal server error"}
	var failure *domain.Error
	var plain *protocol.RPCError
	switch {
	case errors.As(err, &plain):
		rpc = plain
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
		s.log("unhandled RPC error: %v", err)
	}
	message, err := protocol.MarshalError(id, rpc)
	if err != nil {
		s.log("encode RPC error: %v", err)
		return
	}
	c.enqueue(message)
}

// Params reads the parameters of a request, which may be left out.
func Params(message *protocol.Message) (domain.Object, error) {
	if len(message.Params) == 0 {
		return domain.Object{}, nil
	}
	value, err := domain.Decode(message.Params)
	if err != nil {
		return nil, err
	}
	object, ok := value.(domain.Object)
	if !ok {
		return nil, domain.Invalid("params", "expected an object")
	}
	return object, nil
}

// Unknown is the answer to a method that nobody handles.
func Unknown(method string) error {
	return &domain.Error{RPC: domain.RPCMethodNotFound, Message: "Unknown method: " + method}
}
