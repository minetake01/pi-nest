package runtime

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
)

func TestTheMonitorDoesNotGiveASessionTheSameMemoryTwice(t *testing.T) {
	rt := New(config.Config{
		NodeID: "node-1", HostOS: domain.HostOS(runtime.GOOS), StateDir: t.TempDir(),
	}, nil)
	openRecord(t, rt)
	live := &liveSession{
		session:   &agent.Session{SessionID: "s1"},
		recorder:  &hubclient.Recorder{Client: rt.record, SessionID: "s1", NodeID: "node-1", HostOS: domain.HostOS(runtime.GOOS)},
		running:   true,
		delivered: map[string]bool{},
	}
	note := sessionmonitor.Delivery{
		Phase: sessionmonitor.PhaseInitial, ModelType: "decision", Model: "direct:openai/judge",
		Content: "Use tabs.", UnitIDs: []string{"u1"}, DurationMS: 12,
	}
	if !rt.deliverMonitorNote(live, note) {
		t.Fatal("the note was not delivered")
	}
	if !live.delivered["u1"] || len(live.supplements) != 1 || !strings.Contains(live.supplements[0], "Use tabs.") {
		t.Fatalf("live = %+v", live)
	}
	events, err := rt.recordDB.ReadEvents(context.Background(), hubdb.EventQuery{
		SessionID: &live.session.SessionID, Kinds: []string{"session_monitor_note"},
	})
	if err != nil || len(events) != 1 {
		t.Fatalf("events = %+v, %v", events, err)
	}
	if restarted := rt.deliveredMemories("s1"); !restarted["u1"] || len(restarted) != 1 {
		t.Fatalf("delivered after a restart = %v", restarted)
	}
	notRunning := &liveSession{session: live.session, recorder: live.recorder, delivered: map[string]bool{}}
	if rt.deliverMonitorNote(notRunning, note) || len(notRunning.delivered) != 0 || len(notRunning.supplements) != 0 {
		t.Fatalf("a note was delivered while no turn was running: %+v", notRunning)
	}
}
