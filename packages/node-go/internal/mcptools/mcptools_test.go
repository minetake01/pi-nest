package mcptools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/minetake01/pi-nest/node-go/internal/approval"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/tools"
)

type echoInput struct {
	Text string `json:"text"`
}

func newTestConnection(t *testing.T) *Connection {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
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
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Connection{server: "test-server", session: session, names: map[string]string{}}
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

var _ = approval.DecisionAllowOnce
