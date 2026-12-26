package mcptools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// ServerConfig is one Hub-distributed MCP server definition cached on the
// node. Either Command (stdio) or URL (Streamable HTTP) is set.
type ServerConfig struct {
	Server  string            `json:"server"`
	Command []string          `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (c ServerConfig) Validate() error {
	if strings.TrimSpace(c.Server) == "" {
		return fmt.Errorf("MCP server name is required")
	}
	if len(c.Command) == 0 && strings.TrimSpace(c.URL) == "" {
		return fmt.Errorf("MCP server %s needs a command or URL", c.Server)
	}
	return nil
}

type Connection struct {
	server  string
	session *mcp.ClientSession
	names   map[string]string
	closed  bool
	mu      sync.Mutex
}

func Connect(ctx context.Context, config ServerConfig, httpClient *http.Client) (*Connection, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "pi-nest-node", Version: "0.1.0"}, nil)

	var transport mcp.Transport
	if len(config.Command) > 0 {
		command := exec.Command(config.Command[0], config.Command[1:]...)
		command.Env = os.Environ()
		for key, value := range config.Env {
			command.Env = append(command.Env, key+"="+value)
		}
		transport = &mcp.CommandTransport{Command: command}
	} else {
		httpTransport := httpClient
		if len(config.Headers) > 0 {
			base := httpClient
			if base == nil {
				base = http.DefaultClient
			}
			httpTransport = &http.Client{Transport: headerTransport{base: base.Transport, headers: config.Headers}}
		}
		transport = &mcp.StreamableClientTransport{Endpoint: config.URL, HTTPClient: httpTransport}
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to MCP server %s: %w", config.Server, err)
	}
	return &Connection{server: config.Server, session: session, names: map[string]string{}}, nil
}

func (c *Connection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.session.Close()
}

// ToolAdapters lists the server's tools with namespaced names. The original
// MCP tool name is kept in the returned map so calls use the server's spelling.
func (c *Connection) ToolAdapters(ctx context.Context) ([]tools.Tool, error) {
	result, err := c.session.ListTools(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list MCP tools on %s: %w", c.server, err)
	}
	adapters := make([]tools.Tool, 0, len(result.Tools))
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, tool := range result.Tools {
		if tool == nil || tool.Name == "" {
			continue
		}
		name := namespace(c.server, tool.Name)
		schema := json.RawMessage("{}")
		if tool.InputSchema != nil {
			encoded, err := json.Marshal(tool.InputSchema)
			if err != nil {
				return nil, fmt.Errorf("encode MCP tool %s schema: %w", tool.Name, err)
			}
			schema = encoded
		}
		c.names[name] = tool.Name
		adapters = append(adapters, &toolAdapter{
			connection:  c,
			name:        name,
			original:    tool.Name,
			description: tool.Description,
			schema:      schema,
		})
	}
	return adapters, nil
}

func (c *Connection) call(ctx context.Context, originalName string, arguments json.RawMessage) (tools.Result, error) {
	var args any
	if len(arguments) > 0 {
		if err := json.Unmarshal(arguments, &args); err != nil {
			return tools.Result{Text: fmt.Sprintf("Invalid arguments for MCP tool %s: %v", originalName, err), IsError: true}, nil
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	result, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: originalName, Arguments: args})
	if err != nil {
		return tools.Result{}, fmt.Errorf("The call to %s on MCP server %s failed: %w. If it could have changed anything, check the current state before you repeat it.", originalName, c.server, err)
	}
	return convertResult(result), nil
}

func convertResult(result *mcp.CallToolResult) tools.Result {
	if result == nil {
		return tools.Result{Text: ""}
	}
	parts := make([]string, 0, len(result.Content)+1)
	images := []model.Image{}
	for _, content := range result.Content {
		switch value := content.(type) {
		case *mcp.TextContent:
			parts = append(parts, value.Text)
		case *mcp.ImageContent:
			switch value.MIMEType {
			case "image/png", "image/jpeg", "image/gif", "image/webp":
				images = append(images, model.Image{MIMEType: value.MIMEType, Data: value.Data})
				parts = append(parts, fmt.Sprintf("[image %d: %s]", len(images), value.MIMEType))
			default:
				parts = append(parts, fmt.Sprintf("[image not shown: models do not accept %s]", value.MIMEType))
			}
		case *mcp.ResourceLink:
			parts = append(parts, fmt.Sprintf("[resource: %s]", value.URI))
		default:
			if content != nil {
				encoded, err := json.Marshal(content)
				if err == nil {
					parts = append(parts, string(encoded))
				}
			}
		}
	}
	if result.StructuredContent != nil && len(parts) == 0 {
		if encoded, err := json.Marshal(result.StructuredContent); err == nil {
			parts = append(parts, string(encoded))
		}
	}
	return tools.Result{Text: strings.Join(parts, "\n"), Images: images, IsError: result.IsError}
}

type toolAdapter struct {
	connection  *Connection
	name        string
	original    string
	description string
	schema      json.RawMessage
}

func (t *toolAdapter) Name() string { return t.name }

func (t *toolAdapter) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: t.description, Parameters: t.schema}
}

func (t *toolAdapter) Execute(ctx context.Context, args json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	return t.connection.call(ctx, t.original, args)
}

// ApprovalRequest makes every external MCP tool go through the approval gate.
// The arguments travel as the command text so the judge sees what will run.
func (t *toolAdapter) ApprovalRequest(call model.ToolCall) (approval.Request, bool) {
	arguments := string(call.Arguments)
	if arguments == "" {
		arguments = "{}"
	}
	return approval.Request{
		ToolName:    t.name,
		Title:       fmt.Sprintf("MCP tool %s on %s", t.original, t.connection.server),
		Description: t.description,
		Command:     fmt.Sprintf("%s %s", t.name, arguments),
		Options: []approval.Option{
			{OptionID: "allow_once", Name: "Allow", Kind: "allow_once"},
			{OptionID: "reject_once", Name: "Reject", Kind: "reject_once"},
		},
	}, true
}

func namespace(server, tool string) string {
	clean := func(value string) string {
		var b strings.Builder
		for _, r := range value {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
				b.WriteRune(r)
			default:
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	name := "mcp__" + clean(server) + "__" + clean(tool)
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	for key, value := range h.headers {
		clone.Header.Set(key, value)
	}
	base := h.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}
