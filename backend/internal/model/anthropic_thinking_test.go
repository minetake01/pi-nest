package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEachClaudeIsToldToThinkInTheWayItAccepts(t *testing.T) {
	const adaptive = `{"display":"summarized","type":"adaptive"}`
	for _, test := range []struct{ model, level, thinking, effort string }{
		{"claude-opus-4-20250514", "low", `{"budget_tokens":2048,"type":"enabled"}`, ""},
		{"claude-haiku-4-5-20251001", "low", `{"budget_tokens":2048,"type":"enabled"}`, ""},
		{"anthropic/claude-opus-4.6", "xhigh", `{"budget_tokens":16384,"type":"enabled"}`, ""},
		{"claude-haiku-4-5", "off", "", ""},
		{"claude-opus-4-8", "max", adaptive, "max"},
		{"claude-haiku-5-5", "minimal", adaptive, "low"},
		{"claude-haiku-5-5", "off", `{"type":"disabled"}`, ""},
		{"claude-sonnet-5", "off", `{"type":"disabled"}`, ""},
		{"claude-opus-5-6", "high", adaptive, "high"},
		{"claude-opus-5-6", "off", `{"type":"adaptive"}`, "low"},
		{"claude-sonnet-7-20280101", "off", `{"type":"adaptive"}`, "low"},
		{"qwen3.8-flash", "medium", adaptive, "medium"},
		{"qwen3.8-flash", "off", `{"type":"disabled"}`, ""},
		{"claude-opus-5-6", "", "", ""},
	} {
		params, err := anthropicParams(Request{
			Model:         Reference{Backend: BackendDirect, Provider: ProviderAnthropic, Model: test.model},
			ThinkingLevel: test.level,
			Messages:      []Message{{Role: RoleUser, Content: []Content{TextContent("hi")}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		var sent struct {
			Thinking map[string]any `json:"thinking"`
			Output   struct {
				Effort string `json:"effort"`
			} `json:"output_config"`
		}
		if err := json.Unmarshal(raw, &sent); err != nil {
			t.Fatal(err)
		}
		thinking := ""
		if sent.Thinking != nil {
			sorted, _ := json.Marshal(sent.Thinking)
			thinking = string(sorted)
		}
		if thinking != test.thinking || sent.Output.Effort != test.effort {
			t.Errorf("%s at %q: thinking = %s, effort = %q", test.model, test.level, thinking, sent.Output.Effort)
		}
	}
}

func TestOnlyAModelThatAlwaysThinksDoesNotOfferOff(t *testing.T) {
	for reference, want := range map[Reference]bool{
		{BackendDirect, ProviderAnthropic, "claude-opus-5-6"}:            false,
		{BackendDirect, ProviderAnthropicCompatible, "claude-fable-5-2"}: false,
		{BackendDirect, ProviderAnthropic, "claude-haiku-5-5"}:           true,
		{BackendDirect, ProviderOpenCodeGo, "claude-opus-5-6"}:           true,
		{BackendDirect, ProviderGoogle, "gemini-3.8-flash"}:              false,
		{BackendDirect, ProviderGoogle, "gemini-2.5-pro"}:                false,
		{BackendDirect, ProviderGoogle, "gemini-2.5-flash-lite"}:         true,
	} {
		if got := CanStopThinking(reference); got != want {
			t.Errorf("%s = %v", reference, got)
		}
	}
}

const anthropicReply = `event: message_start
data: {"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed"}}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"hidden"}}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":"ok"}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}

event: message_stop
data: {"type":"message_stop"}

`

func TestThinkingThatCannotBeReadIsSentBackAndMayOutliveItsConversation(t *testing.T) {
	var bodies []string
	refuse := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if refuse && r.Header.Get("anthropic-beta") == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: The block is bound to a different conversation"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, anthropicReply)
	}))
	defer server.Close()
	client, err := NewAnthropic(AnthropicConfig{BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	user := Message{Role: RoleUser, Content: []Content{TextContent("hi")}}
	request := Request{
		Model:         Reference{Backend: BackendDirect, Provider: ProviderAnthropic, Model: "claude-opus-5-6"},
		ThinkingLevel: "medium", Messages: []Message{user},
	}
	first, err := Complete(context.Background(), client, request)
	if err != nil {
		t.Fatal(err)
	}
	refuse = true
	request.System = "changed instructions"
	request.Messages = []Message{user, first.Message, user}
	if _, err := Complete(context.Background(), client, request); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 3 {
		t.Fatalf("calls = %d", len(bodies))
	}
	for _, want := range []string{`"signature":"signed"`, `"data":"hidden"`} {
		if !strings.Contains(bodies[1], want) {
			t.Fatalf("%s is missing in %s", want, bodies[1])
		}
	}
	if strings.Contains(bodies[1], "drop_block") || !strings.Contains(bodies[2], `"prefix_mismatch_behavior":"drop_block"`) {
		t.Fatalf("calls = %v", bodies[1:])
	}
}
