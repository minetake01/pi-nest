package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
)

func TestANodeRemembersAfterARestartWhichMemoriesASessionKnows(t *testing.T) {
	rt := newNode(t, "")
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(mustRequest(t, rt, "sessions.create", `{}`)), &created); err != nil {
		t.Fatal(err)
	}
	session, err := rt.live.Get(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.live.Turn(session, func(context.Context) (model.StopReason, error) {
		_, err := session.Deliver(sessionmonitor.Delivery{
			Phase: sessionmonitor.PhaseInitial, ModelType: "decision", Model: "direct:openai/judge",
			Content: "Use tabs.", UnitIDs: []string{"u1"}, DurationMS: 12,
		})
		return model.StopEndTurn, err
	}); err != nil {
		t.Fatal(err)
	}
	stored := session.Owned()
	stored.Messages = append(stored.Messages, model.Message{Role: model.RoleTool, Content: []model.Content{
		model.ToolResultContent(model.ToolResult{ToolCallID: "c1", Name: "memory_search", Text: `{"units":[{"id":"u2"}]}`}),
	}})
	if err := rt.sessions.Save(stored); err != nil {
		t.Fatal(err)
	}
	again, err := rt.loadSession(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if known := again.KnownMemories(); !known["u1"] || !known["u2"] || len(known) != 2 {
		t.Fatalf("known after a restart = %v", known)
	}
}
