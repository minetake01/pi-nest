package mcptools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

type echoInput struct {
	Text string `json:"text"`
}

func newTestConnection(t *testing.T) *Connection {
	t.Helper()
	server := newTestServer()
	server.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "Echo text back",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string"},
			},
			"required": []string{"text"},
		},
	}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input echoInput
		if err := json.Unmarshal(request.Params.Arguments, &input); err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "echo:" + input.Text}}}, nil
	})
	return connectTo(t, server)
}

func newTestServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
}

func connectTo(t *testing.T, server *mcp.Server) *Connection {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	connection := newConnection(ServerConfig{Server: "test-server"})
	if err := connection.open(context.Background(), clientTransport); err != nil {
		t.Fatal(err)
	}
	return connection
}

func TestToolAdaptersNamespaceAndCallTools(t *testing.T) {
	connection := newTestConnection(t)
	defer connection.Close()
	adapters, err := connection.ToolAdapters(context.Background())
	if err != nil {
		t.Fatalf("ToolAdapters: %v", err)
	}
	if len(adapters) != 1 {
		t.Fatalf("adapters = %d", len(adapters))
	}
	adapter := adapters[0]
	if adapter.Name() != "mcp__test-server__echo" {
		t.Fatalf("name = %q", adapter.Name())
	}
	if adapter.Definition().Description != "Echo text back" {
		t.Fatalf("definition = %+v", adapter.Definition())
	}
	var schema map[string]any
	if err := json.Unmarshal(adapter.Definition().Parameters, &schema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if schema["type"] != "object" {
		t.Fatalf("schema = %v", schema)
	}
	result, err := adapter.Execute(context.Background(), json.RawMessage(`{"text":"hello"}`), &tools.Environment{Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.IsError || result.Text != "echo:hello" {
		t.Fatalf("result = %+v", result)
	}
}

func TestEveryMCPToolRequiresApproval(t *testing.T) {
	connection := newTestConnection(t)
	defer connection.Close()
	adapters, err := connection.ToolAdapters(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := adapters[0].(tools.ApprovalCandidate)
	if !ok {
		t.Fatal("MCP tool does not implement ApprovalCandidate")
	}
	request, required := adapter.ApprovalRequest(model.ToolCall{
		ID:        "call-1",
		Name:      adapters[0].Name(),
		Arguments: json.RawMessage(`{"text":"hello"}`),
	})
	if !required || request.ToolName != adapters[0].Name() || !strings.Contains(request.Command, "hello") {
		t.Fatalf("approval request = %+v required=%v", request, required)
	}
	if len(request.Options) != 2 || request.Options[0].Kind != "allow_once" {
		t.Fatalf("options = %+v", request.Options)
	}
}

func TestNamespaceKeepsValidToolNameCharacters(t *testing.T) {
	name := namespace("my server/1", "do.thing")
	if name != "mcp__my_server_1__do_thing" {
		t.Fatalf("name = %q", name)
	}
	if len(namespace(strings.Repeat("a", 60), "tool")) > 64 {
		t.Fatal("namespaced tool name exceeds 64 chars")
	}
}

// slowConnection has a tool that runs until it is cancelled, or for the given
// time, and reports progress when it is asked to.
func slowConnection(t *testing.T, runs time.Duration, reports bool) (c *Connection, cancelled chan struct{}) {
	t.Helper()
	server, cancelled := newTestServer(), make(chan struct{})
	server.AddTool(&mcp.Tool{Name: "slow", InputSchema: map[string]any{"type": "object"}},
		func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			end, tick := time.After(runs), time.NewTicker(50*time.Millisecond)
			defer tick.Stop()
			for step := 1.0; ; step++ {
				select {
				case <-ctx.Done():
					close(cancelled)
					return nil, ctx.Err()
				case <-end:
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil
				case <-tick.C:
				}
				if reports {
					_ = request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: request.Params.GetProgressToken(), Progress: step})
				}
			}
		})
	c = connectTo(t, server)
	t.Cleanup(func() { _ = c.Close() })
	return c, cancelled
}

func timedOut(t *testing.T, c *Connection, cancelled chan struct{}, want string) {
	t.Helper()
	result, err := c.call(context.Background(), "slow", nil)
	if err != nil || !result.IsError || result.Outcome == nil || result.Outcome.Kind != tools.OutcomeTimedOut || !strings.Contains(result.Text, want) {
		t.Fatalf("result = %+v, %v", result, err)
	}
	select {
	case <-cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("the server was not told to stop")
	}
}

func TestACallOfASilentServerTimesOut(t *testing.T) {
	c, cancelled := slowConnection(t, time.Minute, false)
	c.timeout = 200 * time.Millisecond
	timedOut(t, c, cancelled, "nor reported progress for 0.2 seconds")
}

func TestProgressKeepsACallAlive(t *testing.T) {
	c, _ := slowConnection(t, 2*time.Second, true)
	c.timeout = time.Second
	if result, err := c.call(context.Background(), "slow", nil); err != nil || result.IsError || result.Text != "done" {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestProgressDoesNotKeepACallAliveForever(t *testing.T) {
	c, cancelled := slowConnection(t, time.Minute, true)
	c.limit = 300 * time.Millisecond
	timedOut(t, c, cancelled, "the longest a call may take")
}

func TestACancelledTurnIsNoTimeout(t *testing.T) {
	c, _ := slowConnection(t, time.Minute, false)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if result, err := c.call(ctx, "slow", nil); err == nil {
		t.Fatalf("result = %+v", result)
	}
}

func TestAServerCanHaveItsOwnTimeout(t *testing.T) {
	if c := newConnection(ServerConfig{}); c.timeout != time.Minute || c.limit != 30*time.Minute {
		t.Fatalf("by default %s, at most %s", c.timeout, c.limit)
	}
	if c := newConnection(ServerConfig{TimeoutSeconds: 300}); c.timeout != 5*time.Minute {
		t.Fatalf("timeout = %s", c.timeout)
	}
}

var _ = approval.DecisionAllowOnce
