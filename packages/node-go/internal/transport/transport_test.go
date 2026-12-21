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

	"github.com/minetake01/pi-nest/node-go/internal/protocol"
)

type registerParams struct {
	NodeID   string        `json:"node_id"`
	HostOS   string        `json:"host_os"`
	Epoch    uint64        `json:"epoch"`
	Projects []Project     `json:"projects"`
	Config   RuntimeConfig `json:"config"`
}

func TestTransportRegistersAndHandlesHubRequest(t *testing.T) {
	const token = "test-token"
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	registered := make(chan registerParams, 1)
	serverDone := make(chan error, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+token {
			http.Error(w, "bad authorization", http.StatusUnauthorized)
			return
		}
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

		echo, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "hub-1",
			"method":  "test.echo",
			"params":  map[string]any{"value": "ok"},
		})
		if err != nil {
			serverDone <- err
			return
		}
		if err := conn.WriteMessage(websocket.TextMessage, echo); err != nil {
			serverDone <- err
			return
		}

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				serverDone <- err
				return
			}
			message, err := protocol.Parse(data)
			if err != nil {
				serverDone <- err
				return
			}
			if message.IsResponse() && string(message.ID) == `"hub-1"` {
				var result map[string]any
				if err := json.Unmarshal(message.Result, &result); err != nil {
					serverDone <- err
					return
				}
				if result["value"] != "ok" {
					serverDone <- fmt.Errorf("echo result = %v", result)
					return
				}
				serverDone <- nil
				return
			}
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	tr, err := New(Options{
		URL:               wsURL,
		Token:             token,
		NodeID:            "node-1",
		HostOS:            "linux",
		HeartbeatInterval: time.Hour,
		NextEpoch: func() (uint64, error) {
			return 7, nil
		},
		GetProjects: func(context.Context) ([]Project, error) {
			path := "/workspace/project"
			return []Project{{ProjectID: "project-1", LocalPath: &path}}, nil
		},
		GetConfig: func() RuntimeConfig {
			return RuntimeConfig{ApprovalMode: "supervised", GuardAllow: []string{}}
		},
		OnRequest: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			if method != "test.echo" {
				return nil, protocol.NewMethodNotFound(method)
			}
			var input map[string]any
			if err := json.Unmarshal(params, &input); err != nil {
				return nil, err
			}
			return map[string]any{"value": input["value"]}, nil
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
		if params.Config.ApprovalMode != "supervised" || len(params.Config.GuardAllow) != 0 {
			t.Fatalf("config = %+v", params.Config)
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
		t.Fatal("Hub request was not answered")
	}

	tr.Stop()
}
