package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestThinkingGoesBackOnlyToTheEndpointThatSentIt(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		var sent struct {
			Messages []map[string]any `json:"messages"`
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent.Messages = nil
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, delta := range []string{
				fmt.Sprintf(`{"role":"assistant","%s":"first "}`, field),
				fmt.Sprintf(`{"%s":"second"}`, field),
				`{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"read","arguments":"{}"}}]}`,
			} {
				fmt.Fprintf(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":%s}]}\n\n", delta)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()
		client, err := NewOpenAICompatible(OpenAICompatibleConfig{BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
		if err != nil {
			t.Fatal(err)
		}
		// call asks origin for an answer and gives it to target as history.
		call := func(origin, target Reference) map[string]any {
			t.Helper()
			question := Message{Role: RoleUser, Content: []Content{TextContent("go")}}
			answer, err := Complete(context.Background(), client, Request{Model: origin, Messages: []Message{question}})
			if err != nil {
				t.Fatal(err)
			}
			// A session keeps its messages as JSON between calls.
			stored, err := json.Marshal(answer.Message)
			if err != nil {
				t.Fatal(err)
			}
			var restored Message
			if err := json.Unmarshal(stored, &restored); err != nil {
				t.Fatal(err)
			}
			history := []Message{question, restored, {Role: RoleTool, Content: []Content{ToolResultContent(ToolResult{ToolCallID: "call-1", Text: "text"})}}}
			if _, err := Complete(context.Background(), client, Request{Model: target, Messages: history}); err != nil {
				t.Fatal(err)
			}
			return sent.Messages[1]
		}
		deepseek := Reference{Backend: BackendDirect, Provider: ProviderOpenCodeGo, Model: "deepseek"}
		kimi := Reference{Backend: BackendDirect, Provider: ProviderOpenCodeGo, Model: "kimi"}
		other := Reference{Backend: BackendDirect, Provider: ProviderOpenAI, Model: "gpt"}
		sidecar := Reference{Backend: BackendSidecar, Provider: "anthropic", Model: "claude"}
		// The thinking goes back to the model that made it, on the endpoint
		// that sent it: another model reads it as its own answer.
		for _, target := range []Reference{deepseek} {
			if message := call(deepseek, target); message[field] != "first second" || message["tool_calls"] == nil {
				t.Errorf("%s: history sent to %s = %v", field, target, message)
			}
		}
		for _, pair := range [][2]Reference{{deepseek, kimi}, {deepseek, other}, {sidecar, sidecar}} {
			if message := call(pair[0], pair[1]); message[field] != nil || message["tool_calls"] == nil {
				t.Errorf("%s: history of %s sent to %s = %v", field, pair[0], pair[1], message)
			}
		}
	}
}

func TestOpenAICompatibleSerializesRequestAndStreamsResponse(t *testing.T) {
	serverErrors := make(chan error, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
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
		if payload["model"] != "gpt-test" {
			serverErrors <- fmt.Errorf("model = %v", payload["model"])
		}
		if payload["stream"] != true {
			serverErrors <- fmt.Errorf("stream = %v", payload["stream"])
		}
		if payload["reasoning_effort"] != "high" {
			serverErrors <- fmt.Errorf("reasoning_effort = %v", payload["reasoning_effort"])
		}
		if payload["max_completion_tokens"] != float64(100) {
			serverErrors <- fmt.Errorf("max_completion_tokens = %v", payload["max_completion_tokens"])
		}
		streamOptions, _ := payload["stream_options"].(map[string]any)
		if streamOptions["include_usage"] != true {
			serverErrors <- fmt.Errorf("stream_options = %v", payload["stream_options"])
		}

		messages, _ := payload["messages"].([]any)
		if len(messages) != 4 {
			serverErrors <- fmt.Errorf("messages count = %d", len(messages))
		} else {
			system, _ := messages[0].(map[string]any)
			user, _ := messages[1].(map[string]any)
			assistant, _ := messages[2].(map[string]any)
			tool, _ := messages[3].(map[string]any)
			if system["role"] != "system" || system["content"] != "system prompt" {
				serverErrors <- fmt.Errorf("system = %v", system)
			}
			userParts, _ := user["content"].([]any)
			if len(userParts) != 2 {
				serverErrors <- fmt.Errorf("user parts = %v", user["content"])
			} else {
				imagePart, _ := userParts[1].(map[string]any)
				imageURL, _ := imagePart["image_url"].(map[string]any)
				url, _ := imageURL["url"].(string)
				if !strings.HasPrefix(url, "data:image/png;base64,") {
					serverErrors <- fmt.Errorf("image url = %q", url)
				}
			}
			if assistant["role"] != "assistant" {
				serverErrors <- fmt.Errorf("assistant = %v", assistant)
			}
			toolCalls, _ := assistant["tool_calls"].([]any)
			if len(toolCalls) != 1 {
				serverErrors <- fmt.Errorf("tool calls = %v", assistant["tool_calls"])
			}
			if tool["role"] != "tool" || tool["tool_call_id"] != "call-1" {
				serverErrors <- fmt.Errorf("tool = %v", tool)
			}
		}
		tools, _ := payload["tools"].([]any)
		if len(tools) != 1 {
			serverErrors <- fmt.Errorf("tools = %v", payload["tools"])
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		chunks := []string{
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"think"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"read","arguments":"{\"path\":"}}]},"finish_reason":null}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":null}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"id":"chatcmpl-test","object":"chat.completion.chunk","created":1,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":2,"cache_write_tokens":1},"completion_tokens_details":{"reasoning_tokens":3}}}`,
		}
		for _, chunk := range chunks {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", chunk); err != nil {
				serverErrors <- err
				return
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		serverErrors <- nil
	}))
	defer server.Close()

	client, err := NewOpenAICompatible(OpenAICompatibleConfig{
		BaseURL:    server.URL + "/v1",
		APIKey:     "test-key",
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("NewOpenAICompatible: %v", err)
	}

	reference := Reference{Backend: BackendDirect, Provider: ProviderOpenAI, Model: "gpt-test"}
	response, err := Complete(context.Background(), client, Request{
		Model:           reference,
		System:          "system prompt",
		MaxOutputTokens: 100,
		ThinkingLevel:   "high",
		Messages: []Message{
			{Role: RoleUser, Content: []Content{
				TextContent("look"),
				ImageContent(Image{MIMEType: "image/png", Data: []byte{1, 2, 3}}),
			}},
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
	if response.Model.String() != reference.String() {
		t.Fatalf("Model = %q", response.Model.String())
	}
	if response.Usage.InputTokens != 10 || response.Usage.OutputTokens != 5 || response.Usage.TotalTokens != 15 {
		t.Fatalf("usage = %+v", response.Usage)
	}
	if response.Usage.CacheReadTokens != 2 || response.Usage.CacheWriteTokens != 1 || response.Usage.ReasoningTokens != 3 {
		t.Fatalf("usage details = %+v", response.Usage)
	}
	if len(response.Message.Content) != 3 {
		t.Fatalf("content = %+v", response.Message.Content)
	}
	if response.Message.Content[0].Type != ContentThinking || response.Message.Content[0].Thinking != "think" {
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
