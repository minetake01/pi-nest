package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/prompt"
)

const (
	// compactHeadroom is kept out of the compaction line, so the answer and
	// one more round of tool results still fit before the model's limit.
	compactHeadroom = 32768
	// outputMargin is how much of the room beside the input is not offered to
	// the answer at most, because the size of the input is an estimate.
	outputMargin = 32768
	// minOutputTokens is the least an answer is offered. With less, a wrong
	// estimate would leave the model without a word to say.
	minOutputTokens = 1024
	// keepRecentTokens is how much of the end of the conversation may stay
	// word for word past a summary. Recent work survives a summary poorly,
	// so it is kept as it was written.
	keepRecentTokens = 20000
	// imageTokens is about what providers charge for a large image.
	imageTokens = 1600
	// clippedResult is how much of a tool result a summary request keeps when
	// the whole context no longer fits into the model.
	clippedResult = 2000
)

// compactionThreshold says at how many tokens the next call is preceded by
// a summary: when the headroom or a tenth of the window is left, whichever is
// more. The headroom takes no more than a fifth of the window, or a small one
// would be compacted almost empty.
func compactionThreshold(limits *model.Capabilities) int {
	if limits == nil || limits.ContextWindow <= 0 {
		return 0
	}
	window := limits.ContextWindow
	return max(window*8/10, min(window*9/10, window-compactHeadroom))
}

// fittedOutput is the output limit for a call with that much input. Many
// providers refuse a call whose input and output limit exceed the window
// together, however short the answer would be.
func fittedOutput(limits *model.Capabilities, input int) int {
	if limits == nil {
		return 0
	}
	if limits.MaxOutputTokens <= 0 || limits.ContextWindow <= 0 {
		return limits.MaxOutputTokens
	}
	room := limits.ContextWindow - input
	return min(limits.MaxOutputTokens, max(minOutputTokens, room-min(outputMargin, room/4)))
}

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
	return requestTokens(request)
}

func requestTokens(request model.Request) int {
	return textTokens(request.System) + toolTokens(request.Tools) + messageTokens(request.Messages)
}

func toolTokens(definitions []model.ToolDefinition) int {
	total := 0
	for _, tool := range definitions {
		total += textTokens(tool.Description) + textTokens(string(tool.Parameters))
	}
	return total
}

// request builds the next model call from the session, within what the model
// can take.
func (a *Agent) request(session *Session) (model.Request, *model.Capabilities, error) {
	sent, _, err := a.openings(session)
	if err != nil {
		return model.Request{}, nil, err
	}
	request := model.Request{
		Model:         session.Model,
		SessionID:     session.SessionID,
		System:        prompt.Join(sent.Sections),
		Messages:      contextMessages(session),
		Tools:         sent.definitions(),
		ThinkingLevel: session.ThinkingLevel,
	}
	limits := a.limits(session)
	if limits == nil {
		return request, nil, nil
	}
	if !limits.Tools {
		request.Tools = nil
	}
	request.ThinkingLevel = limits.FitThinking(session.Model, request.ThinkingLevel)
	if !limits.Images {
		request.Messages = withoutImages(request.Messages)
	}
	request.MaxOutputTokens = fittedOutput(limits, session.contextTokens(request))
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
// The end of the conversation is kept word for word after the summary.
func (a *Agent) compactIfFull(ctx context.Context, session *Session, request model.Request, limits *model.Capabilities) (bool, error) {
	threshold := compactionThreshold(limits)
	if threshold <= 0 || float64(session.contextTokens(request)) < float64(threshold) {
		return false, nil
	}
	messages := contextMessages(session)
	keep := a.keptWindow(messages)
	// One message is already the shortest form there is, such as an earlier
	// summary.
	if keep < 2 {
		return false, nil
	}
	return true, a.compact(ctx, session, request, limits, slices.Clone(messages[keep:]))
}

// keptWindow says how much of the end of the context stays word for word
// past a summary. The person's own latest words stay whatever they weigh, with
// what came along with them; beyond them a window of recent messages joins them,
// as long as what is left for the summary does not shrink smaller than what was
// kept. What Pod Harness added by itself has no more right to stay than those.
func (a *Agent) keptWindow(messages []model.Message) int {
	// What nobody has answered yet stands at the end.
	unanswered := len(messages)
	for unanswered > 0 && messages[unanswered-1].Role == model.RoleUser {
		unanswered--
	}
	keep := len(messages)
	if said := slices.IndexFunc(messages[unanswered:], model.Message.FromUser); said >= 0 {
		keep = unanswered + said
	}
	kept := messageTokens(messages[keep:])
	total := messageTokens(messages)
	// In the middle of the work the whole context goes into the summary.
	if unanswered < len(messages) {
		for keep > 0 {
			weight := messageTokens(messages[keep-1 : keep])
			if kept+weight > keepRecentTokens || kept+weight > total-kept-weight {
				break
			}
			kept += weight
			keep--
		}
	}
	// A tool result answers its call: the cut moves back until it does not
	// land between them.
	for keep > 0 && keep < len(messages) && isToolResult(messages[keep]) {
		keep--
	}
	return keep
}

func isToolResult(message model.Message) bool {
	for _, part := range message.Content {
		if part.ToolResult != nil {
			return true
		}
	}
	return false
}

// Compact summarizes the whole context at a person's request.
func (a *Agent) Compact(ctx context.Context, session *Session) error {
	if len(contextMessages(session)) == 0 {
		return errors.New("圧縮する会話がまだありません")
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
	// As it was sent before, so that the provider can reuse its work on it.
	summarized := request.Messages[:len(request.Messages)-len(kept)]
	tokens := session.contextTokens(request)
	clip := limits != nil && limits.ContextWindow > 0 && float64(tokens) > 0.95*float64(limits.ContextWindow)
	if clip {
		summarized = clipped(withoutThinking(summarized))
	}
	request.Messages = append(slices.Clone(summarized), model.Message{
		Role:    model.RoleUser,
		Content: []model.Content{model.TextContent(summaryInstruction)},
	})
	if clip {
		// What was measured is no longer what is sent.
		tokens = requestTokens(request)
	} else {
		tokens += textTokens(summaryInstruction) - messageTokens(kept)
	}
	request.MaxOutputTokens = fittedOutput(limits, tokens)
	response, measured, err := a.call(ctx, session, request, nil)
	if err != nil {
		return fmt.Errorf("文脈を圧縮できません: %w", err)
	}
	// The summary is not part of the conversation, but it costs like the rest.
	if err := a.recordUsage(ctx, session, measured); err != nil {
		return err
	}
	if response.StopReason == model.StopMaxTokens {
		return errors.New("文脈を圧縮できません: 要約が出力の上限で途切れました")
	}
	for _, part := range response.Message.Content {
		if part.ToolCall != nil {
			return errors.New("文脈を圧縮できません: モデルが要約せずにツールを呼びました")
		}
	}
	summary := strings.TrimSpace(joinText(response.Message.Content))
	if summary == "" {
		return errors.New("文脈を圧縮できません: 要約が空でした")
	}
	read, modified := fileLists(session.Messages)
	summary += renderFileLists(read, modified)
	if err := a.record(ctx, session, Event{Kind: EventCompaction, Text: summary}); err != nil {
		return err
	}
	text := "The earlier conversation was replaced by the summary below to free up context. The file contents and tool results it covers are no longer visible to you: read again what you need. Do not comment on the summary.\n\n<summary>\n" + summary + "\n</summary>"
	if len(kept) == 0 {
		text += "\n\nIf work was in progress and no newer message says otherwise, continue it from here."
	} else {
		text += "\n\nThe messages after this one are the most recent part of the conversation, word for word. Where they differ from the summary, they are right."
	}
	// The context begins anew here, so its front can follow the changes. Messages
	// that stay may tell of some, which must not contradict it.
	_, told, err := a.openings(session)
	if err == nil && len(kept) == 0 {
		told, err = a.currentOpening(session)
	}
	if err != nil {
		return err
	}
	if err := a.keepOpenings(session, told, told); err != nil {
		return err
	}
	session.ContextStart = len(session.Messages)
	session.Messages = append(session.Messages, model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}, Origin: model.OriginSummary})
	session.Messages = append(session.Messages, kept...)
	session.MeasuredTokens, session.MeasuredMessages = 0, 0
	return a.options.Sessions.Save(session)
}

// summaryInstruction asks for a summary in one shape, so the sections it
// names are where the next context looks first.
const summaryInstruction = `Summarize the conversation above. The summary replaces it: you will continue the work from the summary without seeing the conversation again. Use this exact format:

## Goal
[What the user is trying to accomplish]

## Constraints
[Requirements, preferences and rejections the user stated, or "(none)"]

## Progress
[What has been done and verified, what is in progress, and what failed]

## Key Decisions
[The decisions made, and why]

## Next Steps
[What should happen next, in order]

## Critical Context
[Findings, relevant file paths, running background jobs, and any other state needed to continue]

Keep every section. Preserve exact file paths, and the exact words of requirements and error messages. If an earlier summary is part of the conversation, fold what it says into these sections instead of copying it forward. Lists of the files read and modified are added automatically. Answer with the summary only and do not call tools.`

// withoutThinking drops the thinking from messages, for a summary request that
// would not fit otherwise.
func withoutThinking(messages []model.Message) []model.Message {
	result := make([]model.Message, 0, len(messages))
	for _, message := range messages {
		content := make([]model.Content, 0, len(message.Content))
		for _, part := range message.Content {
			if part.Type != model.ContentThinking {
				content = append(content, part)
			}
		}
		message.Content = content
		result = append(result, message)
	}
	return result
}

// fileLists walks the session's tool calls and names the files that were
// read and the ones that were written or edited. The walk spans the whole
// session, so a summary carries the file work of the parts that came before
// it too. The shell does not appear here: only the file tools know their
// targets.
func fileLists(messages []model.Message) (read, modified []string) {
	seenRead, seenModified := map[string]bool{}, map[string]bool{}
	for _, message := range messages {
		for _, part := range message.Content {
			if part.ToolCall == nil {
				continue
			}
			var args struct {
				Path string `json:"path"`
			}
			if json.Unmarshal(part.ToolCall.Arguments, &args) != nil || strings.TrimSpace(args.Path) == "" {
				continue
			}
			switch part.ToolCall.Name {
			case "read":
				if !seenRead[args.Path] {
					seenRead[args.Path] = true
					read = append(read, args.Path)
				}
			case "write", "edit":
				if !seenModified[args.Path] {
					seenModified[args.Path] = true
					modified = append(modified, args.Path)
				}
			}
		}
	}
	sort.Strings(read)
	sort.Strings(modified)
	return read, modified
}

// renderFileLists puts the file lists after the summary in the shape the
// next summary expects them in.
func renderFileLists(read, modified []string) string {
	var builder strings.Builder
	if len(read) > 0 {
		builder.WriteString("\n\n<read-files>\n" + strings.Join(read, "\n") + "\n</read-files>")
	}
	if len(modified) > 0 {
		builder.WriteString("\n\n<modified-files>\n" + strings.Join(modified, "\n") + "\n</modified-files>")
	}
	return builder.String()
}
