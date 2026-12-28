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

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"
)

type OpenAICompatibleConfig struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	Headers    map[string]string
	// SessionHeader names the header in which the provider demands the
	// conversation of every call. Empty means that it demands none.
	SessionHeader string
	// AccountOf reads from the response which account answered. nil means that
	// the endpoint has only one.
	AccountOf func(http.Header) string
	// ReasoningReplay says whether the endpoint takes its earlier thinking
	// back. nil means it does, for the model that made it.
	ReasoningReplay *bool
}

// OpenAICompatible is the single adapter for providers that expose the OpenAI
// Chat Completions shape. That includes direct API-key providers, custom
// endpoints, and the subscription sidecar; the backend in the model reference
// decides which credentials and base URL were selected.
type OpenAICompatible struct {
	client          openai.Client
	sessionHeader   string
	accountOf       func(http.Header) string
	reasoningReplay bool
}

func NewOpenAICompatible(config OpenAICompatibleConfig) (*OpenAICompatible, error) {
	if strings.TrimSpace(config.BaseURL) == "" {
		return nil, fmt.Errorf("OpenAI-compatible base URL is required")
	}
	baseURL := strings.TrimRight(config.BaseURL, "/")
	options := []option.RequestOption{
		option.WithBaseURL(baseURL),
		option.WithAPIKey(config.APIKey),
		// The retry belongs to the agent, which waits between the attempts
		// and records each one; the SDK's own would retry in the dark.
		option.WithMaxRetries(0),
	}
	if config.HTTPClient != nil {
		options = append(options, option.WithHTTPClient(config.HTTPClient))
	}
	if strings.HasPrefix(strings.ToLower(baseURL), "http://") {
		options = append(options, option.WithUnsafeAllowHTTP())
	}
	for key, value := range config.Headers {
		options = append(options, option.WithHeader(key, value))
	}
	replay := config.ReasoningReplay == nil || *config.ReasoningReplay
	return &OpenAICompatible{client: openai.NewClient(options...), sessionHeader: config.SessionHeader, accountOf: config.AccountOf, reasoningReplay: replay}, nil
}

func (c *OpenAICompatible) Stream(ctx context.Context, request Request) (<-chan StreamEvent, error) {
	if err := request.Model.Validate(); err != nil {
		return nil, err
	}
	params, err := openAIParams(request, c.reasoningReplay)
	if err != nil {
		return nil, err
	}

	options := []option.RequestOption{}
	if c.sessionHeader != "" {
		if request.SessionID == "" {
			return nil, fmt.Errorf("model %s needs the session id of the call", request.Model)
		}
		options = append(options, option.WithHeader(c.sessionHeader, request.SessionID))
	}

	var answered *http.Response
	options = append(options, option.WithResponseInto(&answered))
	stream := c.client.Chat.Completions.NewStreaming(ctx, params, options...)
	account := ""
	if c.accountOf != nil && answered != nil {
		account = c.accountOf(answered.Header)
	}
	events := make(chan StreamEvent, 32)
	go func() {
		defer close(events)
		defer stream.Close()
		collectOpenAIStream(stream, request.Model, account, events)
	}()
	return events, nil
}

func openAIParams(request Request, reasoningReplay bool) (openai.ChatCompletionNewParams, error) {
	messages := make([]openai.ChatCompletionMessageParamUnion, 0, len(request.Messages)+1)
	if request.System != "" {
		messages = append(messages, openai.SystemMessage(request.System))
	}
	// A tool message carries only text, and the answers to one set of calls
	// must stay together, so their images follow as one user message.
	toolImages := []Content{}
	flushImages := func() error {
		if len(toolImages) == 0 {
			return nil
		}
		converted, err := openAIUserMessage(append([]Content{TextContent("Images returned by the tool calls above:")}, toolImages...))
		messages = append(messages, converted...)
		toolImages = nil
		return err
	}
	for _, message := range request.Messages {
		if message.Role != RoleTool {
			if err := flushImages(); err != nil {
				return openai.ChatCompletionNewParams{}, err
			}
		}
		converted, err := openAIMessage(message, request.Model, reasoningReplay)
		if err != nil {
			return openai.ChatCompletionNewParams{}, err
		}
		messages = append(messages, converted...)
		for _, content := range message.Content {
			if content.Type == ContentToolResult && content.ToolResult != nil {
				for _, image := range content.ToolResult.Images {
					toolImages = append(toolImages, ImageContent(image))
				}
			}
		}
	}
	if err := flushImages(); err != nil {
		return openai.ChatCompletionNewParams{}, err
	}
	tools := make([]openai.ChatCompletionToolUnionParam, 0, len(request.Tools))
	for _, tool := range request.Tools {
		definition, err := functionDefinition(tool)
		if err != nil {
			return openai.ChatCompletionNewParams{}, err
		}
		tools = append(tools, openai.ChatCompletionToolUnionParam{
			OfFunction: &openai.ChatCompletionFunctionToolParam{Function: definition},
		})
	}

	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(request.Model.Model),
		Messages: messages,
		Tools:    tools,
		StreamOptions: openai.ChatCompletionStreamOptionsParam{
			IncludeUsage: openai.Bool(true),
		},
	}
	if request.MaxOutputTokens > 0 {
		// OpenAI's reasoning models refuse the older name, which is the only one
		// many compatible servers know.
		if request.Model.Provider == ProviderOpenAI && request.Model.Backend == BackendDirect {
			params.MaxCompletionTokens = openai.Int(int64(request.MaxOutputTokens))
		} else {
			params.MaxTokens = openai.Int(int64(request.MaxOutputTokens))
		}
	}
	if request.Temperature != nil {
		params.Temperature = openai.Float(*request.Temperature)
	}
	if request.ThinkingLevel != "" {
		effort := request.ThinkingLevel
		if effort == ThinkingOff {
			effort = "none"
		}
		params.ReasoningEffort = shared.ReasoningEffort(effort)
	}
	return params, nil
}

func openAIMessage(message Message, target Reference, reasoningReplay bool) ([]openai.ChatCompletionMessageParamUnion, error) {
	switch message.Role {
	case RoleSystem:
		text := joinText(message.Content)
		if text == "" {
			return nil, nil
		}
		return []openai.ChatCompletionMessageParamUnion{openai.SystemMessage(text)}, nil
	case RoleUser:
		return openAIUserMessage(message.Content)
	case RoleAssistant:
		return openAIAssistantMessage(message.Content, target, reasoningReplay), nil
	case RoleTool:
		result := make([]openai.ChatCompletionMessageParamUnion, 0)
		for _, content := range message.Content {
			if content.Type != ContentToolResult || content.ToolResult == nil {
				continue
			}
			text := content.ToolResult.Text
			if content.ToolResult.IsError {
				// This format has no field for a failure, so the text says it.
				text = "[The tool call failed]\n" + text
			}
			result = append(result, openai.ToolMessage(text, content.ToolResult.ToolCallID))
		}
		return result, nil
	default:
		return nil, fmt.Errorf("unsupported message role %q", message.Role)
	}
}

func openAIUserMessage(content []Content) ([]openai.ChatCompletionMessageParamUnion, error) {
	parts := make([]openai.ChatCompletionContentPartUnionParam, 0, len(content))
	hasImage := false
	for _, part := range content {
		switch part.Type {
		case ContentText:
			if part.Text != "" {
				parts = append(parts, openai.ChatCompletionContentPartUnionParam{
					OfText: &openai.ChatCompletionContentPartTextParam{Text: part.Text},
				})
			}
		case ContentImage:
			if part.Image == nil {
				continue
			}
			hasImage = true
			imageURL := part.Image.URL
			if imageURL == "" {
				if len(part.Image.Data) == 0 {
					return nil, fmt.Errorf("image content has neither URL nor data")
				}
				imageURL = "data:" + part.Image.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(part.Image.Data)
			}
			parts = append(parts, openai.ChatCompletionContentPartUnionParam{
				OfImageURL: &openai.ChatCompletionContentPartImageParam{
					ImageURL: openai.ChatCompletionContentPartImageImageURLParam{URL: imageURL},
				},
			})
		}
	}
	if len(parts) == 0 {
		return nil, nil
	}
	if !hasImage {
		return []openai.ChatCompletionMessageParamUnion{openai.UserMessage(joinText(content))}, nil
	}
	return []openai.ChatCompletionMessageParamUnion{openai.UserMessage(parts)}, nil
}

func openAIAssistantMessage(content []Content, target Reference, reasoningReplay bool) []openai.ChatCompletionMessageParamUnion {
	text := joinText(content)
	toolCalls := make([]openai.ChatCompletionMessageToolCallUnionParam, 0)
	reasoning := map[string]any{}
	for _, part := range content {
		if source := part.Reasoning; source != nil && source.Backend == target.Backend && source.Provider == target.Provider && source.Model == target.Model && reasoningReplay {
			reasoning[source.Field] = part.Thinking
		}
		if part.Type != ContentToolCall || part.ToolCall == nil {
			continue
		}
		arguments := string(part.ToolCall.Arguments)
		if arguments == "" {
			arguments = "{}"
		}
		toolCalls = append(toolCalls, openai.ChatCompletionMessageToolCallUnionParam{
			OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID: part.ToolCall.ID,
				Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
					Name:      part.ToolCall.Name,
					Arguments: arguments,
				},
			},
		})
	}
	if len(toolCalls) == 0 && text == "" {
		return nil
	}
	assistant := &openai.ChatCompletionAssistantMessageParam{}
	if text != "" {
		assistant.Content.OfString = openai.String(text)
	}
	assistant.ToolCalls = toolCalls
	if len(reasoning) > 0 {
		assistant.SetExtraFields(reasoning)
	}
	return []openai.ChatCompletionMessageParamUnion{{OfAssistant: assistant}}
}

func functionDefinition(tool ToolDefinition) (shared.FunctionDefinitionParam, error) {
	if strings.TrimSpace(tool.Name) == "" {
		return shared.FunctionDefinitionParam{}, fmt.Errorf("tool name is required")
	}
	parameters := shared.FunctionParameters{}
	if len(tool.Parameters) > 0 {
		if err := json.Unmarshal(tool.Parameters, &parameters); err != nil {
			return shared.FunctionDefinitionParam{}, fmt.Errorf("tool %s parameters: %w", tool.Name, err)
		}
	}
	definition := shared.FunctionDefinitionParam{
		Name:       tool.Name,
		Parameters: parameters,
	}
	if tool.Description != "" {
		definition.Description = openai.String(tool.Description)
	}
	return definition, nil
}

func joinText(content []Content) string {
	texts := make([]string, 0)
	for _, part := range content {
		if part.Type == ContentText && part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

type openAIToolAccumulator struct {
	index     int
	id        string
	name      string
	arguments strings.Builder
	started   bool
}

func collectOpenAIStream(
	stream interface {
		Next() bool
		Current() openai.ChatCompletionChunk
		Err() error
	},
	reference Reference,
	account string,
	events chan<- StreamEvent,
) {
	toolCalls := make(map[int]*openAIToolAccumulator)
	order := make([]int, 0)
	var text strings.Builder
	var thinking strings.Builder
	thinkingField := ""
	usage := Usage{}
	finishReason := ""

	for stream.Next() {
		chunk := stream.Current()
		if chunk.Usage.TotalTokens != 0 || chunk.Usage.PromptTokens != 0 || chunk.Usage.CompletionTokens != 0 {
			usage = usageFromOpenAI(chunk.Usage)
			value := usage
			events <- StreamEvent{Type: EventUsage, Usage: &value}
		}
		if field, reasoning := reasoningDelta(chunk); reasoning != "" {
			thinkingField = field
			thinking.WriteString(reasoning)
			events <- StreamEvent{Type: EventThinkingDelta, Text: reasoning}
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
			if choice.Delta.Content != "" {
				text.WriteString(choice.Delta.Content)
				events <- StreamEvent{Type: EventTextDelta, Text: choice.Delta.Content}
			}
			for _, toolCall := range choice.Delta.ToolCalls {
				index := int(toolCall.Index)
				acc := toolCalls[index]
				if acc == nil {
					acc = &openAIToolAccumulator{index: index}
					toolCalls[index] = acc
					order = append(order, index)
				}
				if toolCall.ID != "" {
					acc.id = toolCall.ID
				}
				if toolCall.Function.Name != "" {
					acc.name = toolCall.Function.Name
				}
				if !acc.started && (acc.id != "" || acc.name != "") {
					acc.started = true
					events <- StreamEvent{
						Type:       EventToolCallStart,
						Index:      index,
						ToolCallID: acc.id,
						ToolName:   acc.name,
					}
				}
				if toolCall.Function.Arguments != "" {
					acc.arguments.WriteString(toolCall.Function.Arguments)
					events <- StreamEvent{
						Type:           EventToolCallDelta,
						Index:          index,
						ToolCallID:     acc.id,
						ToolName:       acc.name,
						ArgumentsDelta: toolCall.Function.Arguments,
					}
				}
			}
		}
	}
	if err := stream.Err(); err != nil {
		events <- StreamEvent{Type: EventError, Err: withProviderReason(err)}
		return
	}

	message := Message{Role: RoleAssistant}
	if thinking.Len() > 0 {
		part := Content{Type: ContentThinking, Thinking: thinking.String()}
		// Not for the sidecar: it also stands for providers that accept earlier
		// thinking only with a signature, which this format does not carry.
		if reference.Backend == BackendDirect {
			part.Reasoning = &ReasoningSource{Backend: reference.Backend, Provider: reference.Provider, Field: thinkingField, Model: reference.Model}
		}
		message.Content = append(message.Content, part)
	}
	if text.Len() > 0 {
		message.Content = append(message.Content, Content{Type: ContentText, Text: text.String()})
	}
	sort.Ints(order)
	for _, index := range order {
		acc := toolCalls[index]
		arguments := json.RawMessage(acc.arguments.String())
		if len(arguments) == 0 {
			arguments = json.RawMessage("{}")
		}
		message.Content = append(message.Content, ToolCallContent(ToolCall{
			ID:        acc.id,
			Name:      acc.name,
			Arguments: arguments,
		}))
	}
	response := Response{
		Model:      reference,
		Message:    message,
		Usage:      usage,
		StopReason: stopReasonFromOpenAI(finishReason),
		Account:    account,
	}
	events <- StreamEvent{Type: EventDone, Response: &response}
}

// withProviderReason adds what the provider answered: the SDK prints only the
// HTTP status.
func withProviderReason(err error) error {
	var refused *openai.Error
	if errors.As(err, &refused) && refused.Message != "" {
		return fmt.Errorf("%w: %s", err, refused.Message)
	}
	return err
}

func usageFromOpenAI(usage openai.CompletionUsage) Usage {
	total := int(usage.TotalTokens)
	if total == 0 {
		total = int(usage.PromptTokens + usage.CompletionTokens)
	}
	return Usage{
		InputTokens:      int(usage.PromptTokens),
		OutputTokens:     int(usage.CompletionTokens),
		CacheReadTokens:  int(usage.PromptTokensDetails.CachedTokens),
		CacheWriteTokens: int(usage.PromptTokensDetails.CacheWriteTokens),
		ReasoningTokens:  int(usage.CompletionTokensDetails.ReasoningTokens),
		TotalTokens:      total,
	}
}

func stopReasonFromOpenAI(reason string) StopReason {
	switch reason {
	case "stop":
		return StopEndTurn
	case "tool_calls", "function_call":
		return StopToolUse
	case "length":
		return StopMaxTokens
	case "content_filter":
		return StopContentFilter
	default:
		return StopOther
	}
}

func reasoningDelta(chunk openai.ChatCompletionChunk) (field, text string) {
	var raw struct {
		Choices []struct {
			Delta struct {
				ReasoningContent string          `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(chunk.RawJSON()), &raw); err != nil {
		return "", ""
	}
	for _, choice := range raw.Choices {
		if choice.Delta.ReasoningContent != "" {
			return "reasoning_content", choice.Delta.ReasoningContent
		}
		if len(choice.Delta.Reasoning) > 0 {
			if json.Unmarshal(choice.Delta.Reasoning, &text) == nil && text != "" {
				return "reasoning", text
			}
		}
	}
	return "", ""
}
