package live

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

type kept struct{ events []domain.Event }

func (k *kept) Append(_ context.Context, event domain.Event, _ string) error {
	k.events = append(k.events, event)
	return nil
}

func TestTheRecorderSaysWhoseSessionItWas(t *testing.T) {
	project, head := "project-1", "abc123"
	log := &kept{}
	recorder := &Recorder{Log: log, SessionID: "session-1", Meta: domain.EventMeta{NodeID: "node-1", HostOS: "linux", ProjectID: &project, GitHead: &head}}
	if err := recorder.Append(context.Background(), domain.ActorAgent, "tool_call", domain.ToolCallPayload{
		ToolCallID: "c", Name: "read", Kind: "read", Input: json.RawMessage(`{"path":"<a>"}`),
	}); err != nil {
		t.Fatal(err)
	}
	// What the kind does not know, or is wrong, does not enter the log.
	if err := recorder.Append(context.Background(), domain.ActorAgent, "tool_result", domain.ToolResultPayload{Status: "completed"}); err == nil {
		t.Fatal("a result without its call was recorded")
	}
	if len(log.events) != 1 {
		t.Fatalf("events = %+v", log.events)
	}
	event := log.events[0]
	if event.EventID == "" || event.SessionID != "session-1" || event.Meta.NodeID != "node-1" || *event.Meta.ProjectID != project || *event.Meta.GitHead != head {
		t.Fatalf("event = %+v", event)
	}
	if _, ok := domain.ParseTime(event.Ts); !ok || event.Payload["input"].(domain.Object)["path"] != "<a>" {
		t.Fatalf("event = %+v", event)
	}
}
