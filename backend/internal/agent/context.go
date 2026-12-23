package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

const (
	// compactAt leaves room for the answer and for one more round of tool
	// results before the model's limit.
	compactAt = 0.8
	// imageTokens is about what providers charge for a large image.
	imageTokens = 1600
	// clippedResult is how much of a tool result a summary request keeps when
	// the whole context no longer fits into the model.
	clippedResult = 2000
)

func contextMessages(session *Session) []model.Message {
	if session.ContextStart > 0 && session.ContextStart < len(session.Messages) {
		return session.Messages[session.ContextStart:]
	}
	return session.Messages
}

// textTokens estimates on the high side: about four ASCII characters or one
// character of any other script per token.
func textTokens(text string) int {
	ascii := 0
	for index := 0; index < len(text); index++ {
		if text[index] < utf8.RuneSelf {
			ascii++
		}
	}
	return ascii/4 + utf8.RuneCountInString(text) - ascii + 1
}

func messageTokens(messages []model.Message) int {
	total := 0
	for _, message := range messages {
		for _, content := range message.Content {
			total += textTokens(content.Text) + textTokens(content.Thinking)
			if content.Image != nil {
				total += imageTokens
			}
			if content.ToolCall != nil {
				total += textTokens(string(content.ToolCall.Arguments))
			}
			if content.ToolResult != nil {
				total += textTokens(content.ToolResult.Text) + imageTokens*len(content.ToolResult.Images)
			}
		}
	}
	return total
}

// contextTokens takes the provider's own count of the last call and estimates
// only what was added since.
func (s *Session) contextTokens(request model.Request) int {
	if s.MeasuredTokens > 0 && s.MeasuredMessages <= len(s.Messages) {
		return s.MeasuredTokens + messageTokens(s.Messages[s.MeasuredMessages:])
	}
	total := textTokens(request.System) + messageTokens(request.Messages)
	for _, tool := range request.Tools {
		total += textTokens(tool.Description) + textTokens(string(tool.Parameters))
	}
	return total
}

// request builds the next model call from the session, within what the model
// can take.
func (a *Agent) request(session *Session) (model.Request, *model.Capabilities, error) {
	request := model.Request{
		Model:         session.Model,
		SessionID:     session.SessionID,
		Messages:      contextMessages(session),
		Tools:         a.options.Tools.Definitions(),
		ThinkingLevel: session.ThinkingLevel,
	}
	if a.options.SystemPrompt != nil {
		prompt, err := a.options.SystemPrompt(session)
		if err != nil {
			return request, nil, fmt.Errorf("build system prompt: %w", err)
		}
		request.System = prompt
	}
	limits := a.limits(session)
	if limits == nil {
		return request, nil, nil
	}
	request.MaxOutputTokens = limits.MaxOutputTokens
	if !limits.Tools {
		request.Tools = nil
	}
	if !limits.Thinking {
		request.ThinkingLevel = ""
	}
	if !limits.Images {
		request.Messages = withoutImages(request.Messages)
	}
	return request, limits, nil
}

func (a *Agent) limits(session *Session) *model.Capabilities {
	if a.options.Limits == nil {
		return nil
	}
	return a.options.Limits(session.Model)
}

// withoutImages says in words where an image was, so that a model that cannot
// see it does not guess. Messages without images are shared, not copied.
func withoutImages(messages []model.Message) []model.Message {
	const note = "[image not shown: the current model cannot see images]"
	result := slices.Clone(messages)
	for index, message := range result {
		content := slices.Clone(message.Content)
		for at, part := range content {
			switch {
			case part.Type == model.ContentImage:
				content[at] = model.TextContent(note)
			case part.ToolResult != nil && len(part.ToolResult.Images) > 0:
				shown := *part.ToolResult
				shown.Images = nil
				shown.Text = strings.TrimSpace(shown.Text + "\n" + note)
				content[at] = model.ToolResultContent(shown)
			}
		}
		result[index].Content = content
	}
	return result
}

func clipped(messages []model.Message) []model.Message {
	result := withoutImages(messages)
	for _, message := range result {
		for at, part := range message.Content {
			if part.ToolResult == nil {
				continue
			}
			text := []rune(part.ToolResult.Text)
			if len(text) <= clippedResult {
				continue
			}
			short := *part.ToolResult
			short.Text = string(text[:clippedResult]) + "\n[the rest was left out of this summary request]"
			message.Content[at] = model.ToolResultContent(short)
		}
	}
	return result
}

// compactIfFull runs between two model calls, also in the middle of a turn.
// What the person just said is kept word for word after the summary.
func (a *Agent) compactIfFull(ctx context.Context, session *Session, request model.Request, limits *model.Capabilities) (bool, error) {
	if limits == nil || limits.ContextWindow <= 0 ||
		float64(session.contextTokens(request)) < compactAt*float64(limits.ContextWindow) {
		return false, nil
	}
	messages := contextMessages(session)
	keep := len(messages)
	for keep > 0 && messages[keep-1].Role == model.RoleUser {
		keep--
	}
	// One message is already the shortest form there is, such as an earlier summary.
	if keep < 2 {
		return false, nil
	}
	return true, a.compact(ctx, session, request, limits, slices.Clone(messages[keep:]))
}

// Compact summarizes the whole context at a person's request.
func (a *Agent) Compact(ctx context.Context, session *Session) error {
	if len(contextMessages(session)) == 0 {
		return fmt.Errorf("There is nothing to compact yet")
	}
	request, limits, err := a.request(session)
	if err != nil {
		return err
	}
	return a.compact(ctx, session, request, limits, nil)
}

// compact appends the summary as a new message and moves the start of the
// context to it. Earlier messages and the context log stay as they are.
func (a *Agent) compact(ctx context.Context, session *Session, request model.Request, limits *model.Capabilities, kept []model.Message) error {
	summarized := request.Messages[:len(request.Messages)-len(kept)]
	if limits != nil && limits.ContextWindow > 0 && float64(session.contextTokens(request)) > 0.95*float64(limits.ContextWindow) {
		summarized = clipped(summarized)
	}
	request.Messages = append(slices.Clone(summarized), model.Message{
		Role: model.RoleUser,
		Content: []model.Content{model.TextContent(
			"Summarize the conversation so far so that the work can continue in a fresh context. Keep the user's intent and exact requirements, decisions, file paths, findings, and the state of unfinished work. Answer with the summary only and do not call tools.",
		)},
	})
	response, err := a.call(ctx, session, request, false)
	if err != nil {
		return fmt.Errorf("compact the context: %w", err)
	}
	summary := strings.TrimSpace(joinText(response.Message.Content))
	if summary == "" {
		return fmt.Errorf("compact the context: the summary was empty")
	}
	if err := a.record(ctx, session, Event{Kind: EventCompaction, Text: summary}); err != nil {
		return err
	}
	text := "The conversation was compacted. Summary:\n\n" + summary
	if len(kept) == 0 {
		text += "\n\nIf work was in progress, continue it from here."
	}
	session.ContextStart = len(session.Messages)
	session.Messages = append(session.Messages, model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}})
	session.Messages = append(session.Messages, kept...)
	session.MeasuredTokens, session.MeasuredMessages = 0, 0
	return a.options.Sessions.Save(session)
}
