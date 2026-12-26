package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAnthropicSerializesRequestAndStreamsResponse(t *testing.T) {
	serverErrors := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			serverErrors <- fmt.Errorf("path = %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			serverErrors <- fmt.Errorf("authorization = %q", got)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			serverErrors <- err
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			serverErrors <- err
			return
		}
		if payload["model"] != "claude-haiku-4-5" {
			serverErrors <- fmt.Errorf("model = %v", payload["model"])
		}
		if payload["max_tokens"] != float64(8192) {
			serverErrors <- fmt.Errorf("max_tokens = %v", payload["max_tokens"])
		}
		thinking, _ := payload["thinking"].(map[string]any)
		if thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(4096) {
			serverErrors <- fmt.Errorf("thinking = %v", payload["thinking"])
		}
		system, _ := payload["system"].([]any)
		if len(system) != 1 {
			serverErrors <- fmt.Errorf("system = %v", payload["system"])
		} else {
			block, _ := system[0].(map[string]any)
			if block["text"] != "system prompt" {
				serverErrors <- fmt.Errorf("system block = %v", block)
			}
		}
		messages, _ := payload["messages"].([]any)
		if len(messages) != 3 {
			serverErrors <- fmt.Errorf("messages count = %d", len(messages))
		} else {
			assistant, _ := messages[1].(map[string]any)
			content, _ := assistant["content"].([]any)
			if len(content) != 1 {
				serverErrors <- fmt.Errorf("assistant content = %v", assistant["content"])
			} else {
				block, _ := content[0].(map[string]any)
				if block["type"] != "tool_use" || block["name"] != "read" {
					serverErrors <- fmt.Errorf("assistant tool use = %v", block)
				}
			}
			tool, _ := messages[2].(map[string]any)
			toolContent, _ := tool["content"].([]any)
			if len(toolContent) != 1 {
				serverErrors <- fmt.Errorf("tool content = %v", tool["content"])
			} else {
				block, _ := toolContent[0].(map[string]any)
				if block["type"] != "tool_result" || block["tool_use_id"] != "call-1" {
					serverErrors <- fmt.Errorf("tool result = %v", block)
				}
			}
		}
		tools, _ := payload["tools"].([]any)
		if len(tools) != 1 {
			serverErrors <- fmt.Errorf("tools = %v", payload["tools"])
		} else {
			tool, _ := tools[0].(map[string]any)
			if tool["name"] != "read" || tool["input_schema"] == nil {
				serverErrors <- fmt.Errorf("tool = %v", tool)
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		events := []struct {
			name string
			body string
		}{
			{"message_start", `{"type":"message_start","message":{"id":"msg-test","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1,"cache_creation_input_tokens":2,"cache_read_input_tokens":3}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"think"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hello"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":1}`},
			{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"call-1","name":"read","input":{}}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"a.txt\"}"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":2}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":5,"input_tokens":10,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens_details":{"thinking_tokens":3}}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		for _, event := range events {
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.name, event.body); err != nil {
				serverErrors <- err
				return
			}
		}
		serverErrors <- nil
	}))
	defer server.Close()

	client, err := NewAnthropic(AnthropicConfig{
		BaseURL:    server.URL,
		APIKey:     "test-key",
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("NewAnthropic: %v", err)
	}
	reference := Reference{Backend: BackendDirect, Provider: ProviderAnthropic, Model: "claude-haiku-4-5"}
	response, err := Complete(context.Background(), client, Request{
		Model:         reference,
		System:        "system prompt",
		ThinkingLevel: "medium",
		Messages: []Message{
			{Role: RoleUser, Content: []Content{TextContent("look")}},
			{Role: RoleAssistant, Content: []Content{
				ToolCallContent(ToolCall{
					ID:        "call-1",
					Name:      "read",
					Arguments: json.RawMessage(`{"path":"a.txt"}`),
				}),
			}},
			{Role: RoleTool, Content: []Content{
				ToolResultContent(ToolResult{ToolCallID: "call-1", Name: "read", Text: "file text"}),
			}},
		},
		Tools: []ToolDefinition{{
			Name:        "read",
			Description: "read a file",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if err := <-serverErrors; err != nil {
		t.Fatalf("server: %v", err)
	}

	if response.StopReason != StopToolUse {
		t.Fatalf("StopReason = %q", response.StopReason)
	}
	if response.Usage.InputTokens != 15 || response.Usage.TotalTokens != 20 || response.Usage.OutputTokens != 5 || response.Usage.CacheReadTokens != 3 || response.Usage.CacheWriteTokens != 2 || response.Usage.ReasoningTokens != 3 {
		t.Fatalf("usage = %+v", response.Usage)
	}
	if len(response.Message.Content) != 3 {
		t.Fatalf("content = %+v", response.Message.Content)
	}
	if response.Message.Content[0].Type != ContentThinking || response.Message.Content[0].Thinking != "think" || response.Message.Content[0].Signature != "sig" {
		t.Fatalf("thinking = %+v", response.Message.Content[0])
	}
	if response.Message.Content[1].Type != ContentText || response.Message.Content[1].Text != "Hello" {
		t.Fatalf("text = %+v", response.Message.Content[1])
	}
	call := response.Message.Content[2].ToolCall
	if call == nil || call.ID != "call-1" || call.Name != "read" {
		t.Fatalf("tool call = %+v", response.Message.Content[2])
	}
	var arguments map[string]any
	if err := json.Unmarshal(call.Arguments, &arguments); err != nil {
		t.Fatalf("tool arguments: %v", err)
	}
	if arguments["path"] != "a.txt" {
		t.Fatalf("tool arguments = %v", arguments)
	}
}
