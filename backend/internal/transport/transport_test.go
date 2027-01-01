package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/protocol"
)

type registerParams struct {
	domain.NodeStatus
	Epoch uint64 `json:"epoch"`
}

func TestTransportRegistersAndHearsTheHub(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	registered := make(chan registerParams, 1)
	serverDone := make(chan error, 1)
	noticed := make(chan string, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()

		_, data, err := conn.ReadMessage()
		if err != nil {
			serverDone <- err
			return
		}
		register, err := protocol.Parse(data)
		if err != nil {
			serverDone <- err
			return
		}
		if register.Method != "node.register" {
			serverDone <- fmt.Errorf("first method = %q", register.Method)
			return
		}
		var params registerParams
		if err := json.Unmarshal(register.Params, &params); err != nil {
			serverDone <- err
			return
		}
		registered <- params

		result, err := protocol.MarshalResult(register.ID, map[string]any{
			"node_id":       "node-1",
			"registered_at": "2026-12-21T00:00:00Z",
			"epoch":         params.Epoch,
		})
		if err != nil {
			serverDone <- err
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, result); err != nil {
			serverDone <- err
			return
		}

		notice, err := protocol.MarshalNotification("test.notice", map[string]any{"value": "ok"})
		if err == nil {
			err = conn.WriteMessage(websocket.TextMessage, notice)
		}
		serverDone <- err
		_, _, _ = conn.ReadMessage()
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	tr, err := New(Options{
		Dial: func(ctx context.Context) (*websocket.Conn, error) {
			conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
			return conn, err
		},
		NodeID:            "node-1",
		HeartbeatInterval: time.Hour,
		NextEpoch: func() (uint64, error) {
			return 7, nil
		},
		Status: func(context.Context) (domain.NodeStatus, error) {
			path := "/workspace/project"
			return domain.NodeStatus{
				NodeID: "node-1", HostOS: "linux", Projects: []domain.NodeProject{{ProjectID: "project-1", LocalPath: &path}},
				Addresses: []string{"192.0.2.1:8082"},
			}, nil
		},
		OnNotification: func(method string, params json.RawMessage) {
			noticed <- method + string(params)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	select {
	case params := <-registered:
		if params.NodeID != "node-1" || params.HostOS != "linux" || params.Epoch != 7 {
			t.Fatalf("register params = %+v", params)
		}
		if len(params.Projects) != 1 || params.Projects[0].ProjectID != "project-1" {
			t.Fatalf("projects = %+v", params.Projects)
		}
		if len(params.Addresses) != 1 || params.Addresses[0] != "192.0.2.1:8082" {
			t.Fatalf("addresses = %v", params.Addresses)
		}
	case <-ctx.Done():
		t.Fatal("registration was not received")
	}

	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatalf("server: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the server did not finish")
	}
	select {
	case notice := <-noticed:
		if notice != `test.notice{"value":"ok"}` {
			t.Fatalf("notice = %s", notice)
		}
	case <-ctx.Done():
		t.Fatal("the notification was not heard")
	}

	tr.Stop()
}

func TestTheNodeComesBackAfterALoss(t *testing.T) {
	epochs := make(chan uint64, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		register, _ := protocol.Parse(data)
		var params registerParams
		_ = json.Unmarshal(register.Params, &params)
		answer, _ := protocol.MarshalResult(register.ID, map[string]any{"ok": true})
		_ = ws.WriteMessage(websocket.TextMessage, answer)
		epochs <- params.Epoch
		if params.Epoch > 1 {
			_, _, _ = ws.ReadMessage()
		}
	}))
	defer server.Close()
	var epoch uint64
	tr, err := New(Options{
		Dial: func(ctx context.Context) (*websocket.Conn, error) {
			ws, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			return ws, err
		},
		NodeID:    "node-1",
		NextEpoch: func() (uint64, error) { epoch++; return epoch, nil },
		Status:    func(context.Context) (domain.NodeStatus, error) { return domain.NodeStatus{NodeID: "node-1"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Stop()
	// The Hub may be gone before the answer is looked at.
	_ = tr.Start(context.Background())
	for want := uint64(1); want <= 2; want++ {
		select {
		case got := <-epochs:
			if got != want {
				t.Fatalf("epoch = %d, want %d", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("registration %d did not come", want)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); !tr.Connected(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the node does not count as connected")
		}
	}
}
