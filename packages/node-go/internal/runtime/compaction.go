package runtime

import (
	"context"
	"fmt"
	"strings"

	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/model"
)

// compact summarizes the active context and appends the summary as a new
// message. Earlier messages and snapshots stay intact; only the context start
// moves forward for subsequent requests.
func (r *Runtime) compact(ctx context.Context, live *liveSession) error {
	session := live.session
	start := session.ContextStart
	if start < 0 || start >= len(session.Messages) {
		start = 0
	}
	messages := session.Messages[start:]
	if len(messages) == 0 {
		return fmt.Errorf("There is nothing to compact yet")
	}
	client, err := r.factory.Client(ctx, session.Model)
	if err != nil {
		return err
	}
	request := model.Request{
		Model:  session.Model,
		System: "Summarize the conversation into a compact continuation summary. Preserve user intent, decisions, file paths, and the state of ongoing work. Do not call tools.",
		Messages: append(append([]model.Message{}, messages...), model.Message{
			Role:    model.RoleUser,
			Content: []model.Content{model.TextContent("Summarize the conversation so far so work can continue in a fresh context.")},
		}),
		ThinkingLevel: "off",
	}
	response, err := model.Complete(ctx, client, request)
	if err != nil {
		return err
	}
	summary := ""
	for _, content := range response.Message.Content {
		if content.Type == model.ContentText {
			summary += content.Text
		}
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return fmt.Errorf("The compaction summary was empty")
	}
	if _, err := live.recorder.Append(ctx, hub.ActorSystem, "compaction", hub.CompactionPayload{Summary: summary}); err != nil {
		return err
	}
	session.Messages = append(session.Messages, model.Message{
		Role:    model.RoleUser,
		Content: []model.Content{model.TextContent("The conversation was compacted. Summary:\n\n" + summary)},
	})
	session.ContextStart = len(session.Messages) - 1
	return r.sessions.Save(session)
}
