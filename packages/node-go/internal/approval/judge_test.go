package approval

import (
	"context"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/node-go/internal/model"
)

type verdictClient struct {
	text string
}

func (c *verdictClient) Stream(_ context.Context, request model.Request) (<-chan model.StreamEvent, error) {
	events := make(chan model.StreamEvent, 4)
	go func() {
		defer close(events)
		events <- model.StreamEvent{Type: model.EventTextDelta, Text: c.text}
		response := model.Response{
			Model:      request.Model,
			Message:    model.Message{Role: model.RoleAssistant, Content: []model.Content{model.TextContent(c.text)}},
			StopReason: model.StopEndTurn,
		}
		events <- model.StreamEvent{Type: model.EventDone, Response: &response}
	}()
	return events, nil
}

func TestModelJudgeParsesVerdict(t *testing.T) {
	reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "judge"}
	judge := &ModelJudge{
		Reference: reference,
		ClientFor: func(context.Context, model.Reference) (model.Client, error) {
			return &verdictClient{text: "{\"safe\": true, \"reason\": \"read-only listing\"}"}, nil
		},
	}
	safe, reason, err := judge.Judge(context.Background(), Request{ToolName: "bash", Command: "ls"})
	if err != nil {
		t.Fatal(err)
	}
	if !safe || !strings.Contains(reason, "read-only") {
		t.Fatalf("safe=%v reason=%q", safe, reason)
	}
}

func TestModelJudgeRejectsInvalidVerdict(t *testing.T) {
	reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "judge"}
	judge := &ModelJudge{
		Reference: reference,
		ClientFor: func(context.Context, model.Reference) (model.Client, error) {
			return &verdictClient{text: "I think it is fine"}, nil
		},
	}
	if _, _, err := judge.Judge(context.Background(), Request{ToolName: "bash", Command: "rm -rf build"}); err == nil {
		t.Fatal("invalid verdict accepted")
	}
}
