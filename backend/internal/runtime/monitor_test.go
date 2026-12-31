package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
)

func TestANodeRemembersAfterARestartWhichMemoriesASessionWasGiven(t *testing.T) {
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
	again, err := rt.loadSession(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if delivered := again.Delivered(); !delivered["u1"] || len(delivered) != 1 {
		t.Fatalf("delivered after a restart = %v", delivered)
	}
}
