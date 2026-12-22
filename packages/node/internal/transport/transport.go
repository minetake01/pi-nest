package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/node/internal/protocol"
)

const (
	defaultHeartbeatInterval = 15 * time.Second
	defaultRequestTimeout    = 30 * time.Second
	maxReconnectDelay        = 30 * time.Second
)

type Project struct {
	ProjectID string  `json:"project_id"`
	LocalPath *string `json:"local_path"`
}

type RuntimeConfig struct {
	ApprovalMode string   `json:"approval_mode"`
	GuardAllow   []string `json:"guard_allow"`
}

type Options struct {
	URL               string
	Token             string
	NodeID            string
	HostOS            string
	HeartbeatInterval time.Duration
	NextEpoch         func() (uint64, error)
	GetProjects       func(context.Context) ([]Project, error)
	GetConfig         func() RuntimeConfig
	OnRegistered      func(epoch uint64)
	OnRequest         func(context.Context, string, json.RawMessage) (any, error)
	OnNotification    func(method string, params json.RawMessage)
	Logger            func(string)
}

type pendingCall struct {
	ch     chan *protocol.Message
	method string
}

type Transport struct {
	opts Options

	mu            sync.Mutex
	conn          *websocket.Conn
	writeMu       sync.Mutex
	pending       map[string]*pendingCall
	nextID        int64
	epoch         uint64
	stopped       bool
	reconnecting  bool
	heartbeatStop chan struct{}
	stopCh        chan struct{}
	stopOnce      sync.Once
	wg            sync.WaitGroup
}

func New(opts Options) (*Transport, error) {
	if opts.URL == "" {
		return nil, fmt.Errorf("transport URL is required")
	}
	if opts.Token == "" {
		return nil, fmt.Errorf("transport token is required")
	}
	if opts.NodeID == "" {
		return nil, fmt.Errorf("transport node id is required")
	}
	if opts.HostOS == "" {
		return nil, fmt.Errorf("transport host OS is required")
	}
	if opts.NextEpoch == nil {
		return nil, fmt.Errorf("transport epoch source is required")
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = defaultHeartbeatInterval
	}
	if opts.Logger == nil {
		opts.Logger = func(string) {}
	}
	return &Transport{
		opts:    opts,
		pending: make(map[string]*pendingCall),
		stopCh:  make(chan struct{}),
	}, nil
}

func (t *Transport) Start(ctx context.Context) error {
	if err := t.connect(ctx); err != nil {
		t.Stop()
		return err
	}
	return nil
}

func (t *Transport) Stop() {
	t.stopOnce.Do(func() { close(t.stopCh) })
	t.mu.Lock()
	t.stopped = true
	conn := t.conn
	t.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	t.wg.Wait()
}

func (t *Transport) Epoch() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.epoch
}

func (t *Transport) Notify(method string, params any) error {
	data, err := protocol.MarshalNotification(method, params)
	if err != nil {
		return err
	}
	return t.write(data)
}

func (t *Transport) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	t.mu.Lock()
	if t.conn == nil {
		t.mu.Unlock()
		return nil, fmt.Errorf("node transport is not connected")
	}
	t.nextID++
	id := t.nextID
	key := protocol.IDKey(mustMarshalID(id))
	pending := &pendingCall{
		ch:     make(chan *protocol.Message, 1),
		method: method,
	}
	t.pending[key] = pending
	t.mu.Unlock()

	data, err := protocol.MarshalRequest(id, method, params)
	if err != nil {
		t.removePending(key)
		return nil, err
	}
	if err := t.write(data); err != nil {
		t.removePending(key)
		return nil, err
	}

	select {
	case message := <-pending.ch:
		t.removePending(key)
		if message.Error != nil {
			return nil, message.Error
		}
		return message.Result, nil
	case <-ctx.Done():
		t.removePending(key)
		return nil, fmt.Errorf("node RPC %s: %w", method, ctx.Err())
	}
}

// PublishStatus tells the Hub the node's config or known projects changed
// after it registered.
func (t *Transport) PublishStatus(ctx context.Context) error {
	projects, err := t.opts.GetProjects(ctx)
	if err != nil {
		return fmt.Errorf("load node projects: %w", err)
	}
	_, err = t.Request(ctx, "node.status", map[string]any{
		"node_id":  t.opts.NodeID,
		"epoch":    t.Epoch(),
		"projects": projects,
		"config":   t.opts.GetConfig(),
	})
	return err
}

func (t *Transport) removePending(key string) {
	t.mu.Lock()
	delete(t.pending, key)
	t.mu.Unlock()
}

func (t *Transport) connect(ctx context.Context) error {
	epoch, err := t.opts.NextEpoch()
	if err != nil {
		return fmt.Errorf("allocate node epoch: %w", err)
	}

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+t.opts.Token)
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, t.opts.URL, headers)
	if err != nil {
		return fmt.Errorf("connect to Hub WebSocket: %w", err)
	}

	heartbeatStop := make(chan struct{})
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		_ = conn.Close()
		return context.Canceled
	}
	t.conn = conn
	t.epoch = epoch
	t.heartbeatStop = heartbeatStop
	t.mu.Unlock()

	t.wg.Add(1)
	go t.readLoop(conn)

	projects := []Project{}
	if t.opts.GetProjects != nil {
		projects, err = t.opts.GetProjects(ctx)
		if err != nil {
			t.handleDisconnect(conn)
			return fmt.Errorf("load node projects: %w", err)
		}
		if projects == nil {
			projects = []Project{}
		}
	}
	config := RuntimeConfig{
		ApprovalMode: "auto_safe",
		GuardAllow:   []string{},
	}
	if t.opts.GetConfig != nil {
		config = t.opts.GetConfig()
		if config.GuardAllow == nil {
			config.GuardAllow = []string{}
		}
	}

	registerCtx, cancel := context.WithTimeout(ctx, defaultRequestTimeout)
	raw, err := t.Request(registerCtx, "node.register", map[string]any{
		"node_id":  t.opts.NodeID,
		"host_os":  t.opts.HostOS,
		"epoch":    epoch,
		"projects": projects,
		"config":   config,
	})
	cancel()
	if err != nil {
		t.handleDisconnect(conn)
		return fmt.Errorf("register with Hub: %w", err)
	}
	var result struct {
		NodeID string `json:"node_id"`
		Epoch  uint64 `json:"epoch"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.handleDisconnect(conn)
		return fmt.Errorf("parse node registration: %w", err)
	}
	if result.NodeID != "" && result.NodeID != t.opts.NodeID {
		t.handleDisconnect(conn)
		return fmt.Errorf("Hub registered node %q, expected %q", result.NodeID, t.opts.NodeID)
	}

	if t.opts.OnRegistered != nil {
		t.opts.OnRegistered(epoch)
	}

	t.wg.Add(1)
	go t.heartbeatLoop(conn, heartbeatStop)
	return nil
}

func (t *Transport) readLoop(conn *websocket.Conn) {
	defer t.wg.Done()
	defer t.handleDisconnect(conn)

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		message, err := protocol.Parse(data)
		if err != nil {
			t.opts.Logger(fmt.Sprintf("[node] ignore malformed Hub message: %v", err))
			continue
		}
		switch {
		case message.IsResponse():
			t.dispatchResponse(message)
		case message.IsRequest():
			go t.handleRequest(conn, message)
		case message.IsNotification():
			if t.opts.OnNotification != nil {
				go t.opts.OnNotification(message.Method, message.Params)
			} else {
				t.opts.Logger(fmt.Sprintf("[node] ignore Hub notification %s", message.Method))
			}
		}
	}
}

func (t *Transport) dispatchResponse(message *protocol.Message) {
	key := protocol.IDKey(message.ID)
	t.mu.Lock()
	pending := t.pending[key]
	if pending != nil {
		delete(t.pending, key)
	}
	t.mu.Unlock()
	if pending == nil {
		return
	}
	select {
	case pending.ch <- message:
	default:
	}
}

func (t *Transport) handleRequest(conn *websocket.Conn, message *protocol.Message) {
	var result any
	var err error
	if t.opts.OnRequest == nil {
		err = protocol.NewMethodNotFound(message.Method)
	} else {
		result, err = t.opts.OnRequest(context.Background(), message.Method, message.Params)
	}

	var data []byte
	if err != nil {
		rpcErr := &protocol.RPCError{Code: protocol.ServerError, Message: err.Error()}
		var typed *protocol.RPCError
		if errors.As(err, &typed) {
			rpcErr = typed
		}
		data, err = protocol.MarshalError(message.ID, rpcErr)
	} else {
		data, err = protocol.MarshalResult(message.ID, result)
	}
	if err != nil {
		t.opts.Logger(fmt.Sprintf("[node] encode RPC response: %v", err))
		return
	}
	if err := t.write(data); err != nil {
		t.opts.Logger(fmt.Sprintf("[node] write RPC response: %v", err))
	}
}

func (t *Transport) heartbeatLoop(conn *websocket.Conn, stop <-chan struct{}) {
	defer t.wg.Done()
	ticker := time.NewTicker(t.opts.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), defaultRequestTimeout)
			_, err := t.Request(ctx, "node.heartbeat", map[string]any{
				"node_id": t.opts.NodeID,
				"epoch":   t.Epoch(),
			})
			cancel()
			if err != nil {
				t.opts.Logger(fmt.Sprintf("[node] heartbeat failed: %v", err))
			}
		}
	}
}

func (t *Transport) handleDisconnect(conn *websocket.Conn) {
	t.mu.Lock()
	if t.conn != conn {
		t.mu.Unlock()
		return
	}
	t.conn = nil
	heartbeatStop := t.heartbeatStop
	t.heartbeatStop = nil
	pending := t.pending
	t.pending = make(map[string]*pendingCall)
	stopped := t.stopped
	startReconnect := !stopped && !t.reconnecting
	if startReconnect {
		t.reconnecting = true
	}
	t.mu.Unlock()

	if heartbeatStop != nil {
		close(heartbeatStop)
	}
	_ = conn.Close()
	for _, call := range pending {
		select {
		case call.ch <- &protocol.Message{
			Error: &protocol.RPCError{Code: protocol.ServerError, Message: "Hub WebSocket closed"},
		}:
		default:
		}
	}

	if startReconnect {
		t.wg.Add(1)
		go t.reconnectLoop()
	}
}

func (t *Transport) reconnectLoop() {
	defer t.wg.Done()
	delay := time.Second
	for {
		select {
		case <-t.stopCh:
			return
		case <-time.After(delay):
		}

		ctx, cancel := context.WithTimeout(context.Background(), defaultRequestTimeout)
		err := t.connect(ctx)
		cancel()
		if err == nil {
			t.mu.Lock()
			alive := t.conn != nil
			if alive {
				t.reconnecting = false
			}
			t.mu.Unlock()
			if alive {
				return
			}
		} else {
			t.opts.Logger(fmt.Sprintf("[node] reconnect failed: %v", err))
		}
		if delay < maxReconnectDelay {
			delay *= 2
			if delay > maxReconnectDelay {
				delay = maxReconnectDelay
			}
		}
	}
}

func (t *Transport) write(data []byte) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	t.mu.Lock()
	conn := t.conn
	t.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("node transport is not connected")
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return fmt.Errorf("write Hub WebSocket: %w", err)
	}
	return nil
}

func mustMarshalID(id int64) json.RawMessage {
	data, err := json.Marshal(id)
	if err != nil {
		return json.RawMessage("null")
	}
	return data
}
