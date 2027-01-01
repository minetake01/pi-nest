// Package transport keeps a node registered with the Hub: it connects, says what the
// node is, and comes back after every loss.
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pod-harness/backend/internal/conn"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/protocol"
)

const (
	defaultHeartbeatInterval = 15 * time.Second
	heartbeatTimeout         = 15 * time.Second
	requestTimeout           = 30 * time.Second
	maxReconnectDelay        = 30 * time.Second
)

type Options struct {
	Dial              func(context.Context) (*websocket.Conn, error)
	NodeID            string
	HeartbeatInterval time.Duration
	NextEpoch         func() (uint64, error)
	// Status is what the node says of itself now.
	Status func(context.Context) (domain.NodeStatus, error)
	// OnRegistered follows every connection, so what was announced in between
	// can be caught up with.
	OnRegistered   func()
	OnNotification func(method string, params json.RawMessage)
	Logger         func(string)
}

type Transport struct {
	opts Options

	mu sync.Mutex
	// line is nil while there is no connection.
	line         *conn.Line
	registered   bool
	epoch        uint64
	stopped      bool
	reconnecting bool
	wg           sync.WaitGroup
	// life ends with Stop, which so waits for no Hub.
	life context.Context
	stop context.CancelFunc
}

func New(opts Options) (*Transport, error) {
	if opts.Dial == nil {
		return nil, fmt.Errorf("transport dialer is required")
	}
	if opts.NodeID == "" {
		return nil, fmt.Errorf("transport node id is required")
	}
	if opts.Status == nil {
		return nil, fmt.Errorf("transport status source is required")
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
	life, stop := context.WithCancel(context.Background())
	return &Transport{opts: opts, life: life, stop: stop}, nil
}

// Start connects once. After a failure the caller decides between Retry and Stop.
func (t *Transport) Start(ctx context.Context) error { return t.connect(ctx) }

// Retry goes on trying to connect in the background.
func (t *Transport) Retry() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.line == nil {
		t.reconnect()
	}
}

// reconnect begins to try, unless that is going on. The caller holds the lock.
func (t *Transport) reconnect() {
	if t.stopped || t.reconnecting {
		return
	}
	t.reconnecting = true
	t.wg.Go(t.reconnectLoop)
}

// Connected says whether the Hub knows this node right now.
func (t *Transport) Connected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.registered
}

func (t *Transport) Stop() {
	t.stop()
	t.mu.Lock()
	t.stopped = true
	line := t.line
	t.mu.Unlock()
	if line != nil {
		line.Close()
	}
	t.wg.Wait()
}

func (t *Transport) Epoch() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.epoch
}

func (t *Transport) current() (*conn.Line, uint64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.line == nil {
		return nil, 0, conn.ErrLost
	}
	return t.line, t.epoch, nil
}

func (t *Transport) Notify(method string, params any) error {
	line, _, err := t.current()
	if err != nil {
		return err
	}
	return line.Notify(method, params)
}

// PublishStatus tells the Hub what changed about the node after it registered.
func (t *Transport) PublishStatus(ctx context.Context) error {
	line, epoch, err := t.current()
	if err != nil {
		return err
	}
	return t.sendStatus(ctx, line, "node.status", epoch)
}

func (t *Transport) sendStatus(ctx context.Context, line *conn.Line, method string, epoch uint64) error {
	status, err := t.opts.Status(ctx)
	if err != nil {
		return fmt.Errorf("read the node's status: %w", err)
	}
	_, err = line.Request(ctx, method, struct {
		domain.NodeStatus
		Epoch uint64 `json:"epoch"`
	}{status, epoch})
	return err
}

func (t *Transport) connect(ctx context.Context) error {
	epoch, err := t.opts.NextEpoch()
	if err != nil {
		return fmt.Errorf("allocate node epoch: %w", err)
	}
	ws, err := t.opts.Dial(ctx)
	if err != nil {
		return fmt.Errorf("connect to Hub WebSocket: %w", err)
	}
	line := conn.NewLine(ws)
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		line.Close()
		return context.Canceled
	}
	t.line, t.epoch, t.registered = line, epoch, false
	t.wg.Go(func() {
		<-line.Life().Done()
		t.lost(line)
	})
	t.mu.Unlock()
	line.Listen(func(message *protocol.Message) {
		if t.opts.OnNotification != nil {
			// The work that follows from one must not hold up the answers.
			go t.opts.OnNotification(message.Method, message.Params)
		}
	})

	registering, cancel := context.WithTimeout(ctx, requestTimeout)
	err = t.sendStatus(registering, line, "node.register", epoch)
	cancel()
	if err != nil {
		line.Close()
		return fmt.Errorf("register with Hub: %w", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.line != line || t.stopped {
		return conn.ErrLost
	}
	t.registered = true
	if t.opts.OnRegistered != nil {
		go t.opts.OnRegistered()
	}
	t.wg.Go(func() {
		line.Watch(t.opts.HeartbeatInterval, heartbeatTimeout, "node.heartbeat", map[string]any{"node_id": t.opts.NodeID, "epoch": epoch})
	})
	return nil
}

// lost follows the end of a line.
func (t *Transport) lost(line *conn.Line) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.line != line {
		return
	}
	t.line, t.registered = nil, false
	t.reconnect()
}

func (t *Transport) reconnectLoop() {
	for delay := time.Second; ; delay = min(2*delay, maxReconnectDelay) {
		select {
		case <-t.life.Done():
			return
		case <-time.After(delay):
		}
		ctx, cancel := context.WithTimeout(t.life, requestTimeout)
		err := t.connect(ctx)
		cancel()
		if err == nil {
			t.mu.Lock()
			// A line that is lost already leaves the next try to this loop.
			t.reconnecting = t.line == nil
			again := t.reconnecting
			t.mu.Unlock()
			if !again {
				return
			}
		} else if !errors.Is(err, context.Canceled) {
			t.opts.Logger(fmt.Sprintf("[node] reconnect failed: %v", err))
		}
	}
}
