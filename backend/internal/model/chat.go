package model

import (
	"context"
	"encoding/json"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type ContentType string

const (
	ContentText       ContentType = "text"
	ContentImage      ContentType = "image"
	ContentThinking   ContentType = "thinking"
	ContentToolCall   ContentType = "tool_call"
	ContentToolResult ContentType = "tool_result"
)

type Image struct {
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mime_type"`
	Data     []byte `json:"data,omitempty"`
	URL      string `json:"url,omitempty"`
	// SHA256 names the bytes in the write-once store.
	SHA256 string `json:"sha256,omitempty"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name,omitempty"`
	Text       string `json:"text"`
	// Images are what the tool returned besides text.
	Images  []Image `json:"images,omitempty"`
	IsError bool    `json:"is_error,omitempty"`
}

// Content is one ordered part of a message. Keeping text, thinking, tool calls,
// and tool results in the same vocabulary lets the node snapshot exactly what
// the model saw without depending on a provider's wire format.
type Content struct {
	Type      ContentType `json:"type"`
	Text      string      `json:"text,omitempty"`
	Image     *Image      `json:"image,omitempty"`
	Thinking  string      `json:"thinking,omitempty"`
	Signature string      `json:"signature,omitempty"`
	// Reasoning says how an OpenAI-compatible endpoint sent the thinking.
	Reasoning *ReasoningSource `json:"reasoning,omitempty"`
	// Redacted is thinking that only the provider can read.
	Redacted         string      `json:"redacted,omitempty"`
	ThoughtSignature []byte      `json:"thought_signature,omitempty"`
	ToolCall         *ToolCall   `json:"tool_call,omitempty"`
	ToolResult       *ToolResult `json:"tool_result,omitempty"`
}

type Message struct {
	Role    Role      `json:"role"`
	Content []Content `json:"content"`
	// Origin is set on a user message that the user did not write. No provider
	// is told.
	Origin Origin `json:"origin,omitempty"`
}

// Origin says what a message in the user's place is that the user did not write.
type Origin string

const (
	// OriginSkill is the text of a skill that the user called by a command.
	OriginSkill Origin = "skill"
	// OriginMemory is a note of the Session Monitor.
	OriginMemory Origin = "memory"
	// OriginJob is the news that a background job ended.
	OriginJob Origin = "job"
	// OriginSummary is what a compaction put in the place of what was said.
	OriginSummary Origin = "summary"
	// OriginChange tells what differs by now from what stands before the conversation.
	OriginChange Origin = "change"
)

// FromUser says whether the message is what the person wrote.
func (m Message) FromUser() bool { return m.Role == RoleUser && m.Origin == "" }

// ReasoningSource is where thinking came from and the message field it came in.
// The Chat Completions shape has no standard field for it, so only the endpoint
// that sent one is known to take it back.
type ReasoningSource struct {
	Backend  Backend `json:"backend"`
	Provider string  `json:"provider"`
	Field    string  `json:"field"`
	// Model is the model that made the thinking. A signature belongs to its
	// maker: another model on the same endpoint gets plain text it would
	// read as its own answer.
	Model string `json:"model,omitempty"`
}

type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	// Server is the MCP server the tool is from; empty for Pod Harness's own.
	Server string `json:"-"`
}

// Usage counts every token once per direction: the input includes what was read
// from and written to the cache, and the output includes the thinking.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	ReasoningTokens  int `json:"reasoning_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type StopReason string

const (
	StopEndTurn       StopReason = "end_turn"
	StopToolUse       StopReason = "tool_use"
	StopMaxTokens     StopReason = "max_tokens"
	StopContentFilter StopReason = "content_filter"
	StopOther         StopReason = "other"
	// StopCancelled means the person stopped the turn, not the model.
	StopCancelled StopReason = "cancelled"
)

type Request struct {
	Model Reference
	// SessionID is the conversation the call belongs to.
	SessionID       string
	System          string
	Messages        []Message
	Tools           []ToolDefinition
	MaxOutputTokens int
	Temperature     *float64
	ThinkingLevel   string
}

type Response struct {
	Model      Reference
	Message    Message
	Usage      Usage
	StopReason StopReason
	// Account is the subscription login the sidecar answered with.
	Account string
}

type StreamEventType string

const (
	EventTextDelta     StreamEventType = "text_delta"
	EventThinkingDelta StreamEventType = "thinking_delta"
	EventToolCallStart StreamEventType = "tool_call_start"
	EventToolCallDelta StreamEventType = "tool_call_delta"
	EventUsage         StreamEventType = "usage"
	EventDone          StreamEventType = "done"
	EventError         StreamEventType = "error"
)

type StreamEvent struct {
	Type           StreamEventType
	Text           string
	Index          int
	ToolCallID     string
	ToolName       string
	ArgumentsDelta string
	Usage          *Usage
	Response       *Response
	Err            error
}

type Client interface {
	Stream(ctx context.Context, request Request) (<-chan StreamEvent, error)
}

func TextContent(text string) Content {
	return Content{Type: ContentText, Text: text}
}

func ImageContent(image Image) Content {
	return Content{Type: ContentImage, Image: &image}
}

func ToolCallContent(call ToolCall) Content {
	return Content{Type: ContentToolCall, ToolCall: &call}
}

func ToolResultContent(result ToolResult) Content {
	return Content{Type: ContentToolResult, ToolResult: &result}
}
