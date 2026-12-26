package model

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	anthropicconstant "github.com/anthropics/anthropic-sdk-go/v2/shared/constant"
)

type AnthropicConfig struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	Headers    map[string]string
}

type Anthropic struct {
	client anthropic.Client
}

func NewAnthropic(config AnthropicConfig) (*Anthropic, error) {
	baseURL := strings.TrimSpace(config.BaseURL)
	if baseURL == "" {
		return nil, fmt.Errorf("Anthropic base URL is required")
	}
	options := []option.RequestOption{
		// Without this, a call without a key would send whatever Anthropic
		// credential this machine has to somebody else's endpoint.
		option.WithoutEnvironmentDefaults(),
		option.WithBaseURL(strings.TrimRight(baseURL, "/")),
		// The retry belongs to the agent, which waits between the attempts
		// and records each one; the SDK's own would retry in the dark.
		option.WithMaxRetries(0),
	}
	if config.APIKey != "" {
		options = append(options, option.WithAPIKey(config.APIKey))
	}
	if config.HTTPClient != nil {
		options = append(options, option.WithHTTPClient(config.HTTPClient))
	}
	for key, value := range config.Headers {
		options = append(options, option.WithHeader(key, value))
	}
	return &Anthropic{client: anthropic.NewClient(options...)}, nil
}

func (c *Anthropic) Stream(ctx context.Context, request Request) (<-chan StreamEvent, error) {
	if err := request.Model.Validate(); err != nil {
		return nil, err
	}
	params, err := anthropicParams(request)
	if err != nil {
		return nil, err
	}
	stream := c.client.Messages.NewStreaming(ctx, params)
	if params.Thinking.OfAdaptive != nil && boundToAnotherConversation(stream.Err()) {
		// Asked for only after a refusal: other models and compatible endpoints
		// do not know the setting.
		stream = c.client.Messages.NewStreaming(ctx, params,
			option.WithHeaderAdd("anthropic-beta", "thinking-binding-controls-2026-08-01"),
			option.WithJSONSet("thinking.block_binding.prefix_mismatch_behavior", "drop_block"),
		)
	}
	events := make(chan StreamEvent, 32)
	go func() {
		defer close(events)
		defer stream.Close()
		collectAnthropicStream(stream, request.Model, events)
	}()
	return events, nil
}

// boundToAnotherConversation recognizes the refusal of earlier thinking. The
// newer models tie it to the system prompt and the tools it was made under, and
// here both follow the instruction files and skills as they are now.
func boundToAnotherConversation(err error) bool {
	var refused *anthropic.Error
	return errors.As(err, &refused) && refused.StatusCode == http.StatusBadRequest &&
		strings.Contains(refused.Error(), "bound to a different conversation")
}

func anthropicParams(request Request) (anthropic.MessageNewParams, error) {
	maxTokens := int64(request.MaxOutputTokens)
	if maxTokens <= 0 {
		maxTokens = 8192
	}

	system := make([]anthropic.TextBlockParam, 0)
	if request.System != "" {
		system = append(system, anthropic.TextBlockParam{Text: request.System})
	}
	messages := make([]anthropic.MessageParam, 0, len(request.Messages))
	for _, message := range request.Messages {
		if message.Role == RoleSystem {
			if text := joinText(message.Content); text != "" {
				system = append(system, anthropic.TextBlockParam{Text: text})
			}
			continue
		}
		converted, err := anthropicMessage(message)
		if err != nil {
			return anthropic.MessageNewParams{}, err
		}
		messages = append(messages, converted...)
	}
	if len(messages) == 0 {
		return anthropic.MessageNewParams{}, fmt.Errorf("Anthropic request requires at least one message")
	}

	tools := make([]anthropic.ToolUnionParam, 0, len(request.Tools))
	for _, tool := range request.Tools {
		converted, err := anthropicTool(tool)
		if err != nil {
			return anthropic.MessageNewParams{}, err
		}
		tools = append(tools, converted)
	}

	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(request.Model.Model),
		MaxTokens: maxTokens,
		Messages:  messages,
		System:    system,
		Tools:     tools,
	}
	applyAnthropicThinking(&params, request)
	return params, nil
}

func anthropicMessage(message Message) ([]anthropic.MessageParam, error) {
	switch message.Role {
	case RoleUser:
		blocks, err := anthropicUserBlocks(message.Content)
		if err != nil {
			return nil, err
		}
		if len(blocks) == 0 {
			return nil, nil
		}
		return []anthropic.MessageParam{anthropic.NewUserMessage(blocks...)}, nil
	case RoleAssistant:
		blocks, err := anthropicAssistantBlocks(message.Content)
		if err != nil {
			return nil, err
		}
		if len(blocks) == 0 {
			return nil, nil
		}
		return []anthropic.MessageParam{anthropic.NewAssistantMessage(blocks...)}, nil
	case RoleTool:
		blocks := make([]anthropic.ContentBlockParamUnion, 0)
		for _, content := range message.Content {
			if content.Type != ContentToolResult || content.ToolResult == nil {
				continue
			}
			block, err := anthropicToolResult(content.ToolResult)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, anthropic.ContentBlockParamUnion{OfToolResult: block})
		}
		if len(blocks) == 0 {
			return nil, nil
		}
		return []anthropic.MessageParam{anthropic.NewUserMessage(blocks...)}, nil
	default:
		return nil, fmt.Errorf("unsupported message role %q", message.Role)
	}
}

func anthropicToolResult(result *ToolResult) (*anthropic.ToolResultBlockParam, error) {
	block := &anthropic.ToolResultBlockParam{
		ToolUseID: result.ToolCallID,
		IsError:   anthropic.Bool(result.IsError),
	}
	if result.Text != "" {
		block.Content = append(block.Content, anthropic.ToolResultBlockParamContentUnion{
			OfText: &anthropic.TextBlockParam{Text: result.Text},
		})
	}
	for index := range result.Images {
		image, err := anthropicImageBlock(&result.Images[index])
		if err != nil {
			return nil, err
		}
		block.Content = append(block.Content, anthropic.ToolResultBlockParamContentUnion{OfImage: image})
	}
	return block, nil
}

func anthropicUserBlocks(content []Content) ([]anthropic.ContentBlockParamUnion, error) {
	blocks := make([]anthropic.ContentBlockParamUnion, 0, len(content))
	for _, part := range content {
		switch part.Type {
		case ContentText:
			if part.Text != "" {
				blocks = append(blocks, anthropic.ContentBlockParamUnion{
					OfText: &anthropic.TextBlockParam{Text: part.Text},
				})
			}
		case ContentImage:
			block, err := anthropicImageBlock(part.Image)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, anthropic.ContentBlockParamUnion{OfImage: block})
		case ContentToolResult:
			if part.ToolResult == nil {
				continue
			}
			block, err := anthropicToolResult(part.ToolResult)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, anthropic.ContentBlockParamUnion{OfToolResult: block})
		}
	}
	return blocks, nil
}

func anthropicAssistantBlocks(content []Content) ([]anthropic.ContentBlockParamUnion, error) {
	blocks := make([]anthropic.ContentBlockParamUnion, 0, len(content))
	for _, part := range content {
		switch part.Type {
		case ContentText:
			if part.Text != "" {
				blocks = append(blocks, anthropic.ContentBlockParamUnion{
					OfText: &anthropic.TextBlockParam{Text: part.Text},
				})
			}
		case ContentThinking:
			if part.Redacted != "" {
				blocks = append(blocks, anthropic.NewRedactedThinkingBlock(part.Redacted))
				continue
			}
			if part.Signature == "" {
				continue
			}
			blocks = append(blocks, anthropic.ContentBlockParamUnion{
				OfThinking: &anthropic.ThinkingBlockParam{
					Thinking:  part.Thinking,
					Signature: part.Signature,
				},
			})
		case ContentToolCall:
			if part.ToolCall == nil {
				continue
			}
			input := any(map[string]any{})
			if len(part.ToolCall.Arguments) > 0 {
				var value any
				if err := json.Unmarshal(part.ToolCall.Arguments, &value); err != nil {
					return nil, fmt.Errorf("tool %s arguments: %w", part.ToolCall.Name, err)
				}
				input = value
			}
			blocks = append(blocks, anthropic.ContentBlockParamUnion{
				OfToolUse: &anthropic.ToolUseBlockParam{
					ID:    part.ToolCall.ID,
					Name:  part.ToolCall.Name,
					Input: input,
				},
			})
		}
	}
	return blocks, nil
}

func anthropicImageBlock(image *Image) (*anthropic.ImageBlockParam, error) {
	if image == nil {
		return nil, fmt.Errorf("image content is missing")
	}
	if image.URL != "" {
		return &anthropic.ImageBlockParam{
			Source: anthropic.ImageBlockParamSourceUnion{
				OfURL: &anthropic.URLImageSourceParam{URL: image.URL},
			},
		}, nil
	}
	if len(image.Data) == 0 {
		return nil, fmt.Errorf("image content has neither URL nor data")
	}
	mediaType, ok := anthropicImageMediaType(image.MIMEType)
	if !ok {
		return nil, fmt.Errorf("unsupported Anthropic image type %q", image.MIMEType)
	}
	return &anthropic.ImageBlockParam{
		Source: anthropic.ImageBlockParamSourceUnion{
			OfBase64: &anthropic.Base64ImageSourceParam{
				Data:      base64.StdEncoding.EncodeToString(image.Data),
				MediaType: mediaType,
			},
		},
	}, nil
}

func anthropicImageMediaType(mimeType string) (anthropic.Base64ImageSourceMediaType, bool) {
	switch strings.ToLower(mimeType) {
	case "image/jpeg":
		return anthropic.Base64ImageSourceMediaTypeImageJPEG, true
	case "image/png":
		return anthropic.Base64ImageSourceMediaTypeImagePNG, true
	case "image/gif":
		return anthropic.Base64ImageSourceMediaTypeImageGIF, true
	case "image/webp":
		return anthropic.Base64ImageSourceMediaTypeImageWebP, true
	default:
		return "", false
	}
}

func anthropicTool(tool ToolDefinition) (anthropic.ToolUnionParam, error) {
	if strings.TrimSpace(tool.Name) == "" {
		return anthropic.ToolUnionParam{}, fmt.Errorf("tool name is required")
	}
	schema := anthropic.ToolInputSchemaParam{Type: anthropicconstant.Object("object")}
	if len(tool.Parameters) > 0 {
		var raw map[string]any
		if err := json.Unmarshal(tool.Parameters, &raw); err != nil {
			return anthropic.ToolUnionParam{}, fmt.Errorf("tool %s parameters: %w", tool.Name, err)
		}
		if properties, ok := raw["properties"]; ok {
			schema.Properties = properties
		}
		if required, ok := raw["required"].([]any); ok {
			schema.Required = make([]string, 0, len(required))
			for _, item := range required {
				if name, ok := item.(string); ok {
					schema.Required = append(schema.Required, name)
				}
			}
		}
		extra := make(map[string]any)
		for key, value := range raw {
			if key == "type" || key == "properties" || key == "required" {
				continue
			}
			extra[key] = value
		}
		if len(extra) > 0 {
			schema.ExtraFields = extra
		}
	}
	param := &anthropic.ToolParam{
		Name:        tool.Name,
		InputSchema: schema,
	}
	if tool.Description != "" {
		param.Description = anthropic.String(tool.Description)
	}
	return anthropic.ToolUnionParam{OfTool: param}, nil
}

type anthropicBlock struct {
	index     int
	kind      string
	id        string
	name      string
	text      strings.Builder
	thinking  strings.Builder
	signature strings.Builder
	redacted  string
	arguments strings.Builder
}

func collectAnthropicStream(
	stream interface {
		Next() bool
		Current() anthropic.MessageStreamEventUnion
		Err() error
	},
	reference Reference,
	events chan<- StreamEvent,
) {
	blocks := make(map[int]*anthropicBlock)
	usage := Usage{}
	// Anthropic counts the cached input apart from the rest.
	uncached := 0
	total := func() Usage {
		usage.InputTokens = uncached + usage.CacheReadTokens + usage.CacheWriteTokens
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
		return usage
	}
	stopReason := ""

	for stream.Next() {
		event := stream.Current()
		switch event.Type {
		case "message_start":
			uncached = int(event.Message.Usage.InputTokens)
			usage.CacheReadTokens = int(event.Message.Usage.CacheReadInputTokens)
			usage.CacheWriteTokens = int(event.Message.Usage.CacheCreationInputTokens)
			usage.OutputTokens = int(event.Message.Usage.OutputTokens)
			usage.ReasoningTokens = int(event.Message.Usage.OutputTokensDetails.ThinkingTokens)
		case "content_block_start":
			index := int(event.Index)
			block := &anthropicBlock{
				index: index,
				kind:  event.ContentBlock.Type,
				id:    event.ContentBlock.ID,
				name:  event.ContentBlock.Name,

				redacted: event.ContentBlock.Data,
			}
			if event.ContentBlock.Thinking != "" {
				block.thinking.WriteString(event.ContentBlock.Thinking)
				events <- StreamEvent{Type: EventThinkingDelta, Index: index, Text: event.ContentBlock.Thinking}
			}
			if event.ContentBlock.Signature != "" {
				block.signature.WriteString(event.ContentBlock.Signature)
			}
			if event.ContentBlock.Text != "" {
				block.text.WriteString(event.ContentBlock.Text)
				events <- StreamEvent{Type: EventTextDelta, Index: index, Text: event.ContentBlock.Text}
			}
			if block.kind == "tool_use" {
				if input, ok := event.ContentBlock.Input.(map[string]any); ok && len(input) > 0 {
					encoded, err := json.Marshal(input)
					if err != nil {
						events <- StreamEvent{Type: EventError, Err: err}
						return
					}
					block.arguments.Write(encoded)
				}
				events <- StreamEvent{
					Type:       EventToolCallStart,
					Index:      index,
					ToolCallID: block.id,
					ToolName:   block.name,
				}
			}
			blocks[index] = block
		case "content_block_delta":
			index := int(event.Index)
			block := blocks[index]
			if block == nil {
				block = &anthropicBlock{index: index, kind: event.Delta.Type}
				blocks[index] = block
			}
			switch event.Delta.Type {
			case "text_delta":
				block.text.WriteString(event.Delta.Text)
				events <- StreamEvent{Type: EventTextDelta, Index: index, Text: event.Delta.Text}
			case "thinking_delta":
				block.thinking.WriteString(event.Delta.Thinking)
				events <- StreamEvent{Type: EventThinkingDelta, Index: index, Text: event.Delta.Thinking}
			case "signature_delta":
				block.signature.WriteString(event.Delta.Signature)
			case "input_json_delta":
				block.arguments.WriteString(event.Delta.PartialJSON)
				events <- StreamEvent{
					Type:           EventToolCallDelta,
					Index:          index,
					ToolCallID:     block.id,
					ToolName:       block.name,
					ArgumentsDelta: event.Delta.PartialJSON,
				}
			}
		case "message_delta":
			if event.Delta.StopReason != "" {
				stopReason = string(event.Delta.StopReason)
			}
			usage.OutputTokens = int(event.Usage.OutputTokens)
			if event.Usage.InputTokens != 0 {
				uncached = int(event.Usage.InputTokens)
			}
			if event.Usage.CacheReadInputTokens != 0 {
				usage.CacheReadTokens = int(event.Usage.CacheReadInputTokens)
			}
			if event.Usage.CacheCreationInputTokens != 0 {
				usage.CacheWriteTokens = int(event.Usage.CacheCreationInputTokens)
			}
			usage.ReasoningTokens = int(event.Usage.OutputTokensDetails.ThinkingTokens)
			value := total()
			events <- StreamEvent{Type: EventUsage, Usage: &value}
		}
	}
	if err := stream.Err(); err != nil {
		events <- StreamEvent{Type: EventError, Err: err}
		return
	}

	indices := make([]int, 0, len(blocks))
	for index := range blocks {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	message := Message{Role: RoleAssistant}
	for _, index := range indices {
		block := blocks[index]
		switch block.kind {
		case "text":
			if block.text.Len() > 0 {
				message.Content = append(message.Content, Content{Type: ContentText, Text: block.text.String()})
			}
		case "thinking":
			// A block without text still holds the reasoning in its signature.
			if block.thinking.Len() > 0 || block.signature.Len() > 0 {
				message.Content = append(message.Content, Content{
					Type:      ContentThinking,
					Thinking:  block.thinking.String(),
					Signature: block.signature.String(),
				})
			}
		case "redacted_thinking":
			message.Content = append(message.Content, Content{Type: ContentThinking, Redacted: block.redacted})
		case "tool_use":
			arguments := json.RawMessage(block.arguments.String())
			if len(arguments) == 0 {
				arguments = json.RawMessage("{}")
			}
			message.Content = append(message.Content, ToolCallContent(ToolCall{
				ID:        block.id,
				Name:      block.name,
				Arguments: arguments,
			}))
		}
	}
	response := Response{
		Model:      reference,
		Message:    message,
		Usage:      total(),
		StopReason: anthropicStopReason(stopReason),
	}
	events <- StreamEvent{Type: EventDone, Response: &response}
}

func anthropicStopReason(reason string) StopReason {
	switch reason {
	case "end_turn", "stop_sequence":
		return StopEndTurn
	case "tool_use":
		return StopToolUse
	case "max_tokens", "model_context_window_exceeded":
		return StopMaxTokens
	case "refusal":
		return StopContentFilter
	default:
		return StopOther
	}
}
