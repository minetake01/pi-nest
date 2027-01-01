package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/model"
)

func TestSessionsArePackedOnlyWhileNoTurnRuns(t *testing.T) {
	rt := newNode(t, "http://127.0.0.1:1")
	session := agent.NewSession("s", "node-1", t.TempDir(), nil, model.Reference{})
	session.Messages = []model.Message{{Role: model.RoleUser, Content: []model.Content{model.TextContent("hi")}}}
	if err := rt.sessions.Save(session); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	resting := func() int {
		t.Helper()
		ids, err := rt.sessions.Resting(later)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}

	other, err := rt.live.Get("s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.live.Turn(other, func(context.Context) (model.StopReason, error) {
		rt.packSessions(context.Background(), later)
		if resting() != 1 {
			t.Error("a session was packed while a turn was running")
		}
		return model.StopEndTurn, nil
	}); err != nil {
		t.Fatal(err)
	}
	rt.packSessions(context.Background(), time.Now().Add(-packAfter))
	if resting() != 1 {
		t.Fatal("a session in use was packed")
	}
	rt.packSessions(context.Background(), later)
	if resting() != 0 {
		t.Fatal("the session was not packed")
	}
	loaded, err := rt.sessions.Load("s")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 1 {
		t.Fatalf("read back %d messages", len(loaded.Messages))
	}
}
