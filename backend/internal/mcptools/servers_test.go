package mcptools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/minetake01/pod-harness/backend/internal/tools"
)

func TestTheToolboxFollowsTheSavedServers(t *testing.T) {
	connected := 0
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	server.AddTool(&mcp.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { connected++; return server }, nil)
	web := httptest.NewServer(handler)
	defer web.Close()

	ctx, dir := context.Background(), t.TempDir()
	toolbox := tools.NewRegistry(tools.ReadTool{})
	servers := NewServers(dir, toolbox, func(line string) { t.Log(line) })
	defer servers.Close()
	has := func(name string) bool { _, ok := toolbox.Get(name); return ok }
	save := func(configs ...ServerConfig) {
		t.Helper()
		if err := SaveServers(dir, configs); err != nil {
			t.Fatal(err)
		}
	}

	servers.Follow(ctx) // nothing is saved yet
	save(ServerConfig{Server: "gone", URL: "http://127.0.0.1:1"}, ServerConfig{Server: "one", URL: web.URL})
	servers.Follow(ctx)
	if !has("mcp__one__echo") || !has("read") {
		t.Fatal("the server that works is missing")
	}
	before := connected
	if servers.Follow(ctx); connected != before {
		t.Fatal("connected again although nothing changed")
	}
	if servers.Restart(ctx); connected == before || !has("mcp__one__echo") {
		t.Fatal("did not connect again")
	}
	save(ServerConfig{Server: "two", URL: web.URL})
	servers.Follow(ctx)
	if has("mcp__one__echo") || !has("mcp__two__echo") {
		names, _ := json.Marshal(toolbox.Definitions())
		t.Fatalf("tools = %s", strings.ToValidUTF8(string(names), ""))
	}
}
