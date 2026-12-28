package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGoogleParamsConvertMessagesToolsAndThinking(t *testing.T) {
	temperature := 0.2
	contents, config, err := googleParams(Request{
		Model:           Reference{Backend: BackendDirect, Provider: ProviderGoogle, Model: "gemini-test"},
		System:          "system prompt",
		MaxOutputTokens: 100,
		Temperature:     &temperature,
		ThinkingLevel:   "medium",
		Messages: []Message{
			{Role: RoleUser, Content: []Content{
				TextContent("look"),
				ImageContent(Image{MIMEType: "image/png", Data: []byte{1, 2, 3}}),
			}},
			{Role: RoleAssistant, Content: []Content{
				{Type: ContentThinking, Thinking: "think", ThoughtSignature: []byte{4, 5, 6}},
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
		t.Fatalf("googleParams: %v", err)
	}
	if len(contents) != 3 {
		t.Fatalf("contents = %d", len(contents))
	}
	if len(contents[0].Parts) != 2 || contents[0].Parts[0].Text != "look" {
		t.Fatalf("user parts = %+v", contents[0].Parts)
	}
	if contents[0].Parts[1].InlineData == nil || contents[0].Parts[1].InlineData.MIMEType != "image/png" {
		t.Fatalf("image part = %+v", contents[0].Parts[1])
	}
	assistant := contents[1]
	if assistant.Role != "model" || len(assistant.Parts) != 2 {
		t.Fatalf("assistant = %+v", assistant)
	}
	if !assistant.Parts[0].Thought || assistant.Parts[0].Text != "think" || len(assistant.Parts[0].ThoughtSignature) != 3 {
		t.Fatalf("thinking part = %+v", assistant.Parts[0])
	}
	if assistant.Parts[1].FunctionCall == nil || assistant.Parts[1].FunctionCall.Name != "read" {
		t.Fatalf("function call = %+v", assistant.Parts[1])
	}
	tool := contents[2]
	if len(tool.Parts) != 1 || tool.Parts[0].FunctionResponse == nil || tool.Parts[0].FunctionResponse.Name != "read" {
		t.Fatalf("tool content = %+v", tool)
	}
	if tool.Parts[0].FunctionResponse.Response["output"] != "file text" {
		t.Fatalf("tool response = %+v", tool.Parts[0].FunctionResponse.Response)
	}
	if config.SystemInstruction == nil || config.SystemInstruction.Parts[0].Text != "system prompt" {
		t.Fatalf("system instruction = %+v", config.SystemInstruction)
	}
	if len(config.Tools) != 1 || len(config.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("tools = %+v", config.Tools)
	}
	if config.Tools[0].FunctionDeclarations[0].ParametersJsonSchema == nil {
		t.Fatal("function parameters missing")
	}
	if config.ThinkingConfig == nil || !config.ThinkingConfig.IncludeThoughts || config.ThinkingConfig.ThinkingLevel != "MEDIUM" {
		t.Fatalf("thinking config = %+v", config.ThinkingConfig)
	}
	if config.MaxOutputTokens != 100 || config.Temperature == nil || *config.Temperature != float32(0.2) {
		t.Fatalf("generation config = %+v", config)
	}
}

func TestGoogleStreamsThoughtsTextAndToolCall(t *testing.T) {
	serverErrors := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") != "sse" {
			serverErrors <- fmt.Errorf("alt query = %q", r.URL.Query().Get("alt"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		chunks := []string{
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"think","thought":true,"thoughtSignature":"AQID"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"cachedContentTokenCount":3,"thoughtsTokenCount":2,"totalTokenCount":14}}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"read","args":{"path":"a.txt"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"cachedContentTokenCount":3,"thoughtsTokenCount":2,"totalTokenCount":16}}`,
		}
		for _, chunk := range chunks {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", chunk); err != nil {
				serverErrors <- err
				return
			}
		}
		serverErrors <- nil
	}))
	defer server.Close()

	client, err := NewGoogle(context.Background(), GoogleConfig{
		APIKey:     "test-key",
		BaseURL:    server.URL + "/",
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("NewGoogle: %v", err)
	}
	reference := Reference{Backend: BackendDirect, Provider: ProviderGoogle, Model: "gemini-test"}
	response, err := complete(context.Background(), client, Request{
		Model: reference,
		Messages: []Message{
			{Role: RoleUser, Content: []Content{TextContent("hi")}},
		},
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
	if response.Usage.InputTokens != 10 || response.Usage.OutputTokens != 6 || response.Usage.CacheReadTokens != 3 || response.Usage.ReasoningTokens != 2 || response.Usage.TotalTokens != 16 {
		t.Fatalf("usage = %+v", response.Usage)
	}
	if len(response.Message.Content) != 3 {
		t.Fatalf("content = %+v", response.Message.Content)
	}
	if response.Message.Content[0].Type != ContentThinking || response.Message.Content[0].Thinking != "think" {
		t.Fatalf("thinking = %+v", response.Message.Content[0])
	}
	if len(response.Message.Content[0].ThoughtSignature) != 3 {
		t.Fatalf("thought signature = %v", response.Message.Content[0].ThoughtSignature)
	}
	if response.Message.Content[1].Type != ContentText || response.Message.Content[1].Text != "Hello" {
		t.Fatalf("text = %+v", response.Message.Content[1])
	}
	call := response.Message.Content[2].ToolCall
	if call == nil || !strings.HasPrefix(call.ID, "call-") || call.Name != "read" {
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
