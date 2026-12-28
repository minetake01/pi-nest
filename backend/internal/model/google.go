package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"google.golang.org/genai"
)

type GoogleConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type Google struct {
	client *genai.Client
}

func NewGoogle(ctx context.Context, config GoogleConfig) (*Google, error) {
	if strings.TrimSpace(config.APIKey) == "" {
		return nil, fmt.Errorf("Google API key is required")
	}
	clientConfig := &genai.ClientConfig{
		APIKey:     config.APIKey,
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: config.HTTPClient,
	}
	if config.BaseURL != "" {
		clientConfig.HTTPOptions.BaseURL = config.BaseURL
	}
	client, err := genai.NewClient(ctx, clientConfig)
	if err != nil {
		return nil, fmt.Errorf("create Google model client: %w", err)
	}
	return &Google{client: client}, nil
}

func (g *Google) Stream(ctx context.Context, request Request) (<-chan StreamEvent, error) {
	if err := request.Model.Validate(); err != nil {
		return nil, err
	}
	contents, config, err := googleParams(request)
	if err != nil {
		return nil, err
	}
	events := make(chan StreamEvent, 32)
	go func() {
		defer close(events)
		collectGoogleStream(ctx, g.client, request.Model, contents, config, events)
	}()
	return events, nil
}

func googleParams(request Request) ([]*genai.Content, *genai.GenerateContentConfig, error) {
	systemParts := make([]string, 0)
	if request.System != "" {
		systemParts = append(systemParts, request.System)
	}
	contents := make([]*genai.Content, 0, len(request.Messages))
	for _, message := range request.Messages {
		if message.Role == RoleSystem {
			if text := joinText(message.Content); text != "" {
				systemParts = append(systemParts, text)
			}
			continue
		}
		content, err := googleContent(message)
		if err != nil {
			return nil, nil, err
		}
		if content != nil {
			contents = append(contents, content)
		}
	}
	if len(contents) == 0 {
		return nil, nil, fmt.Errorf("Google request requires at least one message")
	}

	declarations := make([]*genai.FunctionDeclaration, 0, len(request.Tools))
	for _, tool := range request.Tools {
		if strings.TrimSpace(tool.Name) == "" {
			return nil, nil, fmt.Errorf("tool name is required")
		}
		declaration := &genai.FunctionDeclaration{
			Name:        tool.Name,
			Description: tool.Description,
		}
		if len(tool.Parameters) > 0 {
			var parameters any
			if err := json.Unmarshal(tool.Parameters, &parameters); err != nil {
				return nil, nil, fmt.Errorf("tool %s parameters: %w", tool.Name, err)
			}
			declaration.ParametersJsonSchema = parameters
		}
		declarations = append(declarations, declaration)
	}

	config := &genai.GenerateContentConfig{}
	if len(systemParts) > 0 {
		config.SystemInstruction = &genai.Content{
			Role:  string(genai.RoleUser),
			Parts: []*genai.Part{{Text: strings.Join(systemParts, "\n\n")}},
		}
	}
	if len(declarations) > 0 {
		config.Tools = []*genai.Tool{{FunctionDeclarations: declarations}}
	}
	if request.MaxOutputTokens > 0 {
		config.MaxOutputTokens = int32(request.MaxOutputTokens)
	}
	if request.Temperature != nil {
		value := float32(*request.Temperature)
		config.Temperature = &value
	}
	if request.ThinkingLevel != "" {
		thinking, err := googleThinking(request.Model.Model, request.ThinkingLevel)
		if err != nil {
			return nil, nil, err
		}
		config.ThinkingConfig = thinking
	}
	return contents, config, nil
}

func googleContent(message Message) (*genai.Content, error) {
	parts := make([]*genai.Part, 0, len(message.Content))
	role := string(genai.RoleUser)
	switch message.Role {
	case RoleUser:
		for _, content := range message.Content {
			switch content.Type {
			case ContentText:
				if content.Text != "" {
					parts = append(parts, &genai.Part{Text: content.Text})
				}
			case ContentImage:
				if content.Image == nil {
					continue
				}
				if len(content.Image.Data) == 0 {
					return nil, fmt.Errorf("Google images require inline data")
				}
				parts = append(parts, &genai.Part{InlineData: &genai.Blob{
					MIMEType: content.Image.MIMEType,
					Data:     content.Image.Data,
				}})
			case ContentToolResult:
				if content.ToolResult == nil {
					continue
				}
				response := map[string]any{}
				if content.ToolResult.IsError {
					response["error"] = content.ToolResult.Text
				} else {
					response["output"] = content.ToolResult.Text
				}
				parts = append(parts, &genai.Part{FunctionResponse: &genai.FunctionResponse{
					ID:       content.ToolResult.ToolCallID,
					Name:     content.ToolResult.Name,
					Response: response,
				}})
			}
		}
	case RoleAssistant:
		role = string(genai.RoleModel)
		for _, content := range message.Content {
			switch content.Type {
			case ContentText:
				if content.Text != "" {
					parts = append(parts, &genai.Part{Text: content.Text})
				}
			case ContentThinking:
				if content.Thinking == "" && len(content.ThoughtSignature) == 0 {
					continue
				}
				parts = append(parts, &genai.Part{
					Text:             content.Thinking,
					Thought:          true,
					ThoughtSignature: content.ThoughtSignature,
				})
			case ContentToolCall:
				if content.ToolCall == nil {
					continue
				}
				arguments := map[string]any{}
				if len(content.ToolCall.Arguments) > 0 {
					if err := json.Unmarshal(content.ToolCall.Arguments, &arguments); err != nil {
						return nil, fmt.Errorf("tool %s arguments: %w", content.ToolCall.Name, err)
					}
				}
				parts = append(parts, &genai.Part{FunctionCall: &genai.FunctionCall{
					ID:   content.ToolCall.ID,
					Name: content.ToolCall.Name,
					Args: arguments,
				}})
			}
		}
	case RoleTool:
		for _, content := range message.Content {
			if content.Type != ContentToolResult || content.ToolResult == nil {
				continue
			}
			response := map[string]any{}
			if content.ToolResult.IsError {
				response["error"] = content.ToolResult.Text
			} else {
				response["output"] = content.ToolResult.Text
			}
			parts = append(parts, &genai.Part{FunctionResponse: &genai.FunctionResponse{
				ID:       content.ToolResult.ToolCallID,
				Name:     content.ToolResult.Name,
				Response: response,
			}})
			for _, image := range content.ToolResult.Images {
				parts = append(parts, &genai.Part{InlineData: &genai.Blob{MIMEType: image.MIMEType, Data: image.Data}})
			}
		}
	default:
		return nil, fmt.Errorf("unsupported message role %q", message.Role)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return &genai.Content{Role: role, Parts: parts}, nil
}

type googleBudget int

const (
	// googleNoBudget models take a level and cannot be told not to think.
	googleNoBudget googleBudget = iota
	// googleBudgetOnly models take a number of tokens, which cannot be zero.
	googleBudgetOnly
	// googleBudgetOrNone models can also be told not to think.
	googleBudgetOrNone
)

// googleBudgetOf goes by the name: only the finished 2.5 generation counts
// tokens instead of taking a level.
func googleBudgetOf(model string) googleBudget {
	switch {
	case strings.Contains(model, "gemini-2.5-flash"):
		return googleBudgetOrNone
	case strings.Contains(model, "gemini-2.5"):
		return googleBudgetOnly
	}
	return googleNoBudget
}

func googleThinking(model, level string) (*genai.ThinkingConfig, error) {
	if !IsThinkingLevel(level) {
		return nil, fmt.Errorf("unsupported Google thinking level %q", level)
	}
	budget := googleBudgetOf(model)
	if budget == googleNoBudget {
		return &genai.ThinkingConfig{IncludeThoughts: level != ThinkingOff, ThinkingLevel: googleThinkingLevel(level)}, nil
	}
	// The Flash models take no more than 24576.
	tokens := map[string]int32{ThinkingOff: 0, "minimal": 512, "low": 2048, "medium": 8192, "high": 16384, "xhigh": 20480, "max": 24576}[level]
	if tokens == 0 && budget == googleBudgetOnly {
		tokens = 128
	}
	return &genai.ThinkingConfig{IncludeThoughts: level != ThinkingOff, ThinkingBudget: &tokens}, nil
}

// googleThinkingLevel gets what the model is known to take. For one that the
// catalog lacks, "off" is the least that all of them take.
func googleThinkingLevel(level string) genai.ThinkingLevel {
	switch level {
	case ThinkingOff, "low":
		return genai.ThinkingLevelLow
	case "minimal":
		return genai.ThinkingLevelMinimal
	case "medium":
		return genai.ThinkingLevelMedium
	case "high":
		return genai.ThinkingLevelHigh
	default:
		return genai.ThinkingLevelXhigh
	}
}

type googleToolCall struct {
	id        string
	name      string
	arguments json.RawMessage
}

func collectGoogleStream(
	ctx context.Context,
	client *genai.Client,
	reference Reference,
	contents []*genai.Content,
	config *genai.GenerateContentConfig,
	events chan<- StreamEvent,
) {
	var thinking strings.Builder
	var text strings.Builder
	var thoughtSignature []byte
	var toolCalls []googleToolCall
	usage := Usage{}
	finishReason := ""

	for response, err := range client.Models.GenerateContentStream(ctx, reference.Model, contents, config) {
		if err != nil {
			events <- StreamEvent{Type: EventError, Err: err}
			return
		}
		if response.UsageMetadata != nil {
			usage = usageFromGoogle(response.UsageMetadata)
			value := usage
			events <- StreamEvent{Type: EventUsage, Usage: &value}
		}
		for _, candidate := range response.Candidates {
			if candidate.FinishReason != "" {
				finishReason = string(candidate.FinishReason)
			}
			if candidate.Content == nil {
				continue
			}
			for _, part := range candidate.Content.Parts {
				if part == nil {
					continue
				}
				if part.Thought && part.Text != "" {
					thinking.WriteString(part.Text)
					if len(part.ThoughtSignature) > 0 {
						thoughtSignature = append([]byte(nil), part.ThoughtSignature...)
					}
					events <- StreamEvent{Type: EventThinkingDelta, Text: part.Text}
				}
				if part.Text != "" && !part.Thought {
					text.WriteString(part.Text)
					events <- StreamEvent{Type: EventTextDelta, Text: part.Text}
				}
				if part.FunctionCall != nil {
					call := part.FunctionCall
					id := call.ID
					if id == "" {
						id = fmt.Sprintf("google-call-%d", len(toolCalls)+1)
					}
					arguments, err := json.Marshal(call.Args)
					if err != nil {
						events <- StreamEvent{Type: EventError, Err: err}
						return
					}
					if len(arguments) == 0 || string(arguments) == "null" {
						arguments = []byte("{}")
					}
					index := len(toolCalls)
					toolCalls = append(toolCalls, googleToolCall{id: id, name: call.Name, arguments: arguments})
					events <- StreamEvent{
						Type:       EventToolCallStart,
						Index:      index,
						ToolCallID: id,
						ToolName:   call.Name,
					}
					events <- StreamEvent{
						Type:           EventToolCallDelta,
						Index:          index,
						ToolCallID:     id,
						ToolName:       call.Name,
						ArgumentsDelta: string(arguments),
					}
				}
			}
		}
	}

	message := Message{Role: RoleAssistant}
	if thinking.Len() > 0 {
		message.Content = append(message.Content, Content{
			Type:             ContentThinking,
			Thinking:         thinking.String(),
			ThoughtSignature: thoughtSignature,
		})
	}
	if text.Len() > 0 {
		message.Content = append(message.Content, Content{Type: ContentText, Text: text.String()})
	}
	for _, call := range toolCalls {
		message.Content = append(message.Content, ToolCallContent(ToolCall{
			ID:        call.id,
			Name:      call.name,
			Arguments: call.arguments,
		}))
	}
	stopReason := googleStopReason(finishReason)
	if len(toolCalls) > 0 {
		stopReason = StopToolUse
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	}
	response := Response{
		Model:      reference,
		Message:    message,
		Usage:      usage,
		StopReason: stopReason,
	}
	events <- StreamEvent{Type: EventDone, Response: &response}
}

func usageFromGoogle(metadata *genai.GenerateContentResponseUsageMetadata) Usage {
	total := int(metadata.TotalTokenCount)
	if total == 0 {
		total = int(metadata.PromptTokenCount + metadata.CandidatesTokenCount + metadata.ThoughtsTokenCount)
	}
	return Usage{
		InputTokens:     int(metadata.PromptTokenCount),
		OutputTokens:    int(metadata.CandidatesTokenCount + metadata.ThoughtsTokenCount),
		CacheReadTokens: int(metadata.CachedContentTokenCount),
		ReasoningTokens: int(metadata.ThoughtsTokenCount),
		TotalTokens:     total,
	}
}

func googleStopReason(reason string) StopReason {
	switch reason {
	case string(genai.FinishReasonStop):
		return StopEndTurn
	case string(genai.FinishReasonMaxTokens):
		return StopMaxTokens
	case string(genai.FinishReasonSafety), string(genai.FinishReasonRecitation):
		return StopContentFilter
	default:
		return StopOther
	}
}
