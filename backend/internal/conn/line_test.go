package conn

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pod-harness/backend/internal/protocol"
)

// lineTo is a line to a device that does with every message what other says.
func lineTo(t *testing.T, other func(ws *websocket.Conn, message *protocol.Message)) *Line {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if message, err := protocol.Parse(data); err == nil {
				other(ws, message)
			}
		}
	}))
	t.Cleanup(server.Close)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	line := NewLine(ws)
	t.Cleanup(line.Close)
	return line
}

func ended(t *testing.T, line *Line) {
	t.Helper()
	select {
	case <-line.Life().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the line goes on")
	}
}

func TestAnswersFindWhoAskedInWhateverOrder(t *testing.T) {
	var first *protocol.Message
	line := lineTo(t, func(ws *websocket.Conn, message *protocol.Message) {
		if first == nil {
			first = message
			return
		}
		for _, asked := range []*protocol.Message{message, first} {
			answer, _ := protocol.MarshalResult(asked.ID, asked.Method)
			_ = ws.WriteMessage(websocket.TextMessage, answer)
		}
		_ = ws.WriteMessage(websocket.TextMessage, []byte("no message"))
		notice, _ := protocol.MarshalNotification("notice", nil)
		_ = ws.WriteMessage(websocket.TextMessage, notice)
	})
	heard := make(chan string, 1)
	line.Listen(func(message *protocol.Message) { heard <- message.Method })
	results := make(chan bool, 2)
	for _, method := range []string{"a", "b"} {
		go func() {
			result, err := line.Request(context.Background(), method, nil)
			results <- err == nil && string(result) == `"`+method+`"`
		}()
	}
	if !<-results || !<-results {
		t.Fatal("an answer went to the wrong one")
	}
	if got := <-heard; got != "notice" {
		t.Fatalf("heard %q", got)
	}
	if !line.Idle() {
		t.Fatal("something is still awaited")
	}
}

func TestTheEndOfALineEndsTheWait(t *testing.T) {
	line := lineTo(t, func(ws *websocket.Conn, _ *protocol.Message) { _ = ws.Close() })
	line.Listen(func(*protocol.Message) {})
	if _, err := line.Request(context.Background(), "a", nil); !errors.Is(err, ErrLost) {
		t.Fatalf("err = %v", err)
	}
	ended(t, line)
	if err := line.Notify("a", nil); !errors.Is(err, ErrLost) {
		t.Fatalf("err = %v", err)
	}
}

func TestOnlySilenceEndsAWatchedLine(t *testing.T) {
	refusing := lineTo(t, func(ws *websocket.Conn, message *protocol.Message) {
		answer, _ := protocol.MarshalError(message.ID, &protocol.RPCError{Message: "no"})
		_ = ws.WriteMessage(websocket.TextMessage, answer)
	})
	refusing.Listen(func(*protocol.Message) {})
	go refusing.Watch(5*time.Millisecond, 5*time.Second, "hello", nil)
	time.Sleep(200 * time.Millisecond)
	if refusing.Life().Err() != nil {
		t.Fatal("a refusal ended the line")
	}

	silent := lineTo(t, func(*websocket.Conn, *protocol.Message) {})
	silent.Listen(func(*protocol.Message) {})
	go silent.Watch(5*time.Millisecond, 500*time.Millisecond, "hello", nil)
	time.Sleep(100 * time.Millisecond)
	if !silent.Idle() {
		t.Fatal("the question whether it is there counts as work")
	}
	ended(t, silent)
}
