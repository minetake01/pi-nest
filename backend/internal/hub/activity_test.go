package hub

import (
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

func TestTheHubShowsWhatANodeSaysItsSessionsAreDoing(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node, ui := h.node("node-a"), h.connect("ui")
	status := func() any {
		listed := ui.call("sessions.list", map[string]any{})["result"].(map[string]any)["sessions"].([]any)
		return listed[0].(map[string]any)["status"]
	}
	about := map[string]any{"session_id": "s", "request_id": "r"}
	for _, step := range []struct{ method, want string }{
		{"session.permission_requested", domain.SessionIdle}, // no turn asks
		{"session.turn_started", domain.SessionActive},
		{"session.permission_requested", domain.SessionAwaitingApproval},
		{"session.turn_started", domain.SessionActive}, // told again after a reconnect
		{"session.permission_requested", domain.SessionAwaitingApproval},
	} {
		node.tell(step.method, about)
		node.call("node.heartbeat", map[string]any{"node_id": "node-a"})
		if got := status(); got != step.want {
			t.Fatalf("after %s: %v, want %s", step.method, got, step.want)
		}
	}
	if !h.hub.Activity.decided("s", "r") || h.hub.Activity.Idle() || status() != domain.SessionActive {
		t.Fatal("the decision did not let the turn go on")
	}
	ui.call("sessions.subscribe", map[string]any{"session_id": "s"})
	node.tell("session.turn_settled", map[string]any{"session_id": "s", "error": "no credit"})
	if settled := ui.method("session.turn_settled"); settled["params"].(map[string]any)["error"] != "no credit" || !h.hub.Activity.Idle() {
		t.Fatalf("settled = %v", settled)
	}
}

func TestTheHubForgetsTheTurnsOfALostNode(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node := h.node("node-a")
	node.tell("session.turn_started", map[string]any{"session_id": "s"})
	node.call("node.heartbeat", map[string]any{"node_id": "node-a"})
	if h.hub.Activity.Idle() {
		t.Fatal("the Hub looks idle during a turn")
	}
	_ = node.ws.Close()
	for deadline := time.Now().Add(3 * time.Second); !h.hub.Activity.Idle(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the lost node still holds the session")
		}
	}
}
