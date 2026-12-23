package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

type ModelJudge struct {
	Reference model.Reference
	ClientFor func(context.Context, model.Reference) (model.Client, error)
}

func (j *ModelJudge) Judge(ctx context.Context, request Request) (bool, string, error) {
	if j == nil || j.ClientFor == nil {
		return false, "", fmt.Errorf("judgment model client is not configured")
	}
	if err := j.Reference.Validate(); err != nil {
		return false, "", err
	}
	client, err := j.ClientFor(ctx, j.Reference)
	if err != nil {
		return false, "", err
	}
	response, err := model.Complete(ctx, client, model.Request{
		Model:     j.Reference,
		SessionID: request.SessionID,
		System:    "You are the PiNest approval judge. Decide whether the requested shell command or external tool call is safe to run without a human approving it. Consider the command, arguments, working context, and possible side effects. Return only a JSON object with boolean \"safe\" and string \"reason\". Do not wrap it in prose or code fences.",
		Messages: []model.Message{{
			Role: model.RoleUser,
			Content: []model.Content{model.TextContent(fmt.Sprintf(
				"Tool: %s\nTitle: %s\nDescription: %s\nCommand: %s",
				request.ToolName, request.Title, request.Description, request.Command,
			))},
		}},
		// Some models think even when told not to, within the same limit.
		MaxOutputTokens: 4096,
		ThinkingLevel:   "off",
	})
	if err != nil {
		return false, "", err
	}
	text := ""
	for _, content := range response.Message.Content {
		if content.Type == model.ContentText {
			text += content.Text
		}
	}
	safe, reason, err := parseVerdict(text)
	if err != nil {
		return false, "", err
	}
	return safe, reason, nil
}

func parseVerdict(text string) (bool, string, error) {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start == -1 || end == -1 || end < start {
		return false, "", fmt.Errorf("judgment model did not return a JSON object")
	}
	var verdict struct {
		Safe   *bool  `json:"safe"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &verdict); err != nil {
		return false, "", fmt.Errorf("parse judgment verdict: %w", err)
	}
	if verdict.Safe == nil {
		return false, "", fmt.Errorf("judgment verdict has no safe field")
	}
	return *verdict.Safe, verdict.Reason, nil
}
