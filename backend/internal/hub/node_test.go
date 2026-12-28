package hub

import (
	"context"
	"testing"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// startNode runs the record of node-a. Each instruction it is given waits in
// asked until the test lets it end.
func startNode(t *testing.T) (h *testHub, asked chan chan struct{}) {
	t.Helper()
	asked = make(chan chan struct{}, 4)
	own := &OwnNode{Name: "node-a", HostOS: "linux", Run: "run", Timeout: 100 * time.Millisecond,
		Ensure: func(context.Context, string) error { return nil }}
	own.Handle = func(_ context.Context, instruction trust.Signed) (trust.Signed, error) {
		end := make(chan struct{})
		asked <- end
		<-end
		return h.keys["node-a"].SignAnswer(instruction, map[string]any{"stop_reason": "end_turn"}, nil)
	}
	h = start(t, own)
	h.session("s", "node-a")
	return h, asked
}

func (h *testHub) prompt() any {
	return h.instruction("ui", "node-a", "agent.session_prompt", `{"session_id":"s"}`)
}

func (h *testHub) tell(method string, params map[string]any) {
	h.Helper()
	params["session_id"] = "s"
	if err := h.hub.NodeNotify(method, params); err != nil {
		h.Fatal(err)
	}
}

func TestOnlyAGUIReachesANode(t *testing.T) {
	h, _ := startNode(t)
	for _, test := range []struct {
		name, method, path string
		want               int
	}{
		{"ui", "GET", "/api/projects", 200},
		{"stranger", "GET", "/api/projects", 401},
		{"stranger", "GET", "/ws", 401},
		{"node-b", "GET", "/api/projects", 403},
		{"node-b", "GET", "/ws", 403},
		{"hub", "GET", "/api/projects", 401},
		{"ui", "POST", "/api/projects", 405},
		{"ui", "GET", "/api/devices", 404},
	} {
		if got, body := h.request(test.name, test.method, test.path, nil); got != test.want {
			t.Errorf("%s %s as %s = %d %s, want %d", test.method, test.path, test.name, got, body, test.want)
		}
	}
}

func TestASessionHasOneTurnAtATimeAndItMayOutlastTheTimeout(t *testing.T) {
	h, asked := startNode(t)
	first, second := h.connect("ui"), h.connect("ui")
	running := first.start("nodes.instruct", h.prompt())
	end := <-asked
	if got := code(second.call("nodes.instruct", h.prompt())); got != float64(domain.RPCWriterLockConflict) {
		t.Fatalf("second prompt = %v", got)
	}
	h.tell("session.permission_requested", map[string]any{"request_id": "r"})
	second.method("session.permission_requested")
	time.Sleep(200 * time.Millisecond)
	close(end)
	if answer := first.answer(running); answer["error"] != nil {
		t.Fatal(answer)
	}
	if !h.hub.turns.Idle() || len(h.hub.turns.waiting()) != 0 {
		t.Fatal("the ended turn still holds the session")
	}
	late := first.start("nodes.instruct", h.instruction("ui", "node-a", "agent.node_settings", `{}`))
	defer close(<-asked)
	if got := code(first.answer(late)); got != float64(domain.RPCHubError) {
		t.Fatalf("an instruction that takes too long = %v", got)
	}
}

func TestATurnTheNodeBeganHoldsTheSessionUntilItSettles(t *testing.T) {
	h, asked := startNode(t)
	ui := h.connect("ui")
	// It can begin before the answer to the last prompt is out.
	running := ui.start("nodes.instruct", h.prompt())
	end := <-asked
	h.tell("session.turn_settled", map[string]any{"stop_reason": "end_turn"})
	h.tell("session.turn_started", map[string]any{})
	close(end)
	ui.answer(running)
	if h.hub.turns.status("s") != "active" {
		t.Fatal("the node's turn ended with the prompt's")
	}
	if got := code(ui.call("nodes.instruct", h.prompt())); got != float64(domain.RPCWriterLockConflict) {
		t.Fatalf("prompt during the node's turn = %v", got)
	}
	ui.call("sessions.subscribe", map[string]any{"session_id": "s"})
	h.tell("session.turn_settled", map[string]any{"error": "no credit"})
	if settled := ui.method("session.turn_settled"); settled["params"].(map[string]any)["error"] != "no credit" || !h.hub.turns.Idle() {
		t.Fatalf("settled = %v", settled)
	}
}

func TestAnArchivedSessionComesBackWhenContinued(t *testing.T) {
	h, asked := startNode(t)
	ui := h.connect("ui")
	set := func() { ui.call("sessions.set_archived", map[string]any{"session_id": "s", "archived": true}) }
	archived := func() any {
		listed := ui.call("sessions.list", map[string]any{})["result"].(map[string]any)["sessions"].([]any)
		return listed[0].(map[string]any)["archived"]
	}
	set()
	running := ui.start("nodes.instruct", h.prompt())
	end := <-asked
	if archived() != false {
		t.Fatal("the continued session is still archived")
	}
	set()
	close(end)
	ui.answer(running)
	if archived() != true {
		t.Fatal("a session archived during its turn came back when the turn ended")
	}
}

func TestTheHubForgetsTheTurnsOfALostNode(t *testing.T) {
	h := startHub(t)
	h.session("s", "node-a")
	node := h.node("node-a")
	if err := node.ws.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "session.turn_started", "params": map[string]any{"session_id": "s"}}); err != nil {
		t.Fatal(err)
	}
	node.call("node.heartbeat", map[string]any{"node_id": "node-a", "epoch": 1})
	if h.hub.turns.Idle() {
		t.Fatal("the Hub looks idle during a turn")
	}
	_ = node.ws.Close()
	for deadline := time.Now().Add(3 * time.Second); !h.hub.turns.Idle(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the lost node still holds the session")
		}
	}
}
