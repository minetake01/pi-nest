package conn

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pod-harness/backend/internal/protocol"
)

const lineWriteLimit = 30 * time.Second

// ErrLost means that the line ended before the answer came. What was asked may have
// been done.
var ErrLost = errors.New("the connection was lost")

// Line is a WebSocket to another device, over which this one asks and hears. One
// goroutine writes, so that a slow device holds up nobody who tells it something.
type Line struct {
	ws   *websocket.Conn
	life context.Context
	end  context.CancelFunc
	wake chan struct{}

	mu      sync.Mutex
	queue   [][]byte
	next    int64
	waiting map[int64]chan *protocol.Message
	// probes are those of the requests that only see whether the other side is there.
	probes int
}

// NewLine takes over a connection. Nothing is sent or heard before Listen.
func NewLine(ws *websocket.Conn) *Line {
	life, end := context.WithCancel(context.Background())
	return &Line{ws: ws, life: life, end: end, wake: make(chan struct{}, 1), waiting: map[int64]chan *protocol.Message{}}
}

// Listen begins the exchange. heard gets the notifications in their order, and holds
// up the answers while it runs.
func (l *Line) Listen(heard func(*protocol.Message)) {
	go l.write()
	go func() {
		defer l.Close()
		for {
			_, data, err := l.ws.ReadMessage()
			if err != nil {
				return
			}
			message, err := protocol.Parse(data)
			switch {
			case err != nil:
				// Whatever it was, nobody waits for it.
			case message.IsNotification():
				heard(message)
			case message.IsResponse():
				l.answered(message)
			}
		}
	}()
}

// Life ends with the line, whoever ends it.
func (l *Line) Life() context.Context { return l.life }

func (l *Line) Close() {
	l.end()
	_ = l.ws.Close()
}

// Idle says that no answer is awaited.
func (l *Line) Idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.waiting) <= l.probes
}

func (l *Line) answered(message *protocol.Message) {
	id, err := strconv.ParseInt(string(message.ID), 10, 64)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if answer := l.waiting[id]; answer != nil {
		delete(l.waiting, id)
		answer <- message
	}
}

func (l *Line) enqueue(data []byte) error {
	if l.life.Err() != nil {
		return ErrLost
	}
	l.mu.Lock()
	l.queue = append(l.queue, data)
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return nil
}

func (l *Line) write() {
	for {
		select {
		case <-l.life.Done():
			return
		case <-l.wake:
		}
		l.mu.Lock()
		queue := l.queue
		l.queue = nil
		l.mu.Unlock()
		for _, data := range queue {
			_ = l.ws.SetWriteDeadline(time.Now().Add(lineWriteLimit))
			if err := l.ws.WriteMessage(websocket.TextMessage, data); err != nil {
				l.Close()
				return
			}
		}
	}
}

// Notify tells something that needs no answer.
func (l *Line) Notify(method string, params any) error {
	data, err := protocol.MarshalNotification(method, params)
	if err != nil {
		return err
	}
	return l.enqueue(data)
}

// Request waits for the answer as long as ctx and the line last. A refusal is a
// *protocol.RPCError.
func (l *Line) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = struct{}{}
	}
	answer := make(chan *protocol.Message, 1)
	l.mu.Lock()
	l.next++
	id := l.next
	l.waiting[id] = answer
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.waiting, id)
		l.mu.Unlock()
	}()
	data, err := protocol.MarshalRequest(id, method, params)
	if err == nil {
		err = l.enqueue(data)
	}
	if err != nil {
		return nil, err
	}
	read := func(message *protocol.Message) (json.RawMessage, error) {
		if message.Error != nil {
			return nil, message.Error
		}
		return message.Result, nil
	}
	select {
	case message := <-answer:
		return read(message)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.life.Done():
		select {
		case message := <-answer:
			// It came just before the end.
			return read(message)
		default:
			return nil, ErrLost
		}
	}
}

// Watch asks something in intervals until the line ends, and ends it when no answer
// comes in time: a device that lost its power says nothing. A refusal is an answer.
func (l *Line) Watch(interval, patience time.Duration, method string, params any) {
	for {
		select {
		case <-l.life.Done():
			return
		case <-time.After(interval):
		}
		if err := l.probe(patience, method, params); err != nil {
			l.Close()
			return
		}
	}
}

func (l *Line) probe(patience time.Duration, method string, params any) error {
	count := func(change int) {
		l.mu.Lock()
		l.probes += change
		l.mu.Unlock()
	}
	count(1)
	defer count(-1)
	ctx, cancel := context.WithTimeout(l.life, patience)
	defer cancel()
	_, err := l.Request(ctx, method, params)
	var refused *protocol.RPCError
	if errors.As(err, &refused) {
		return nil
	}
	return err
}
