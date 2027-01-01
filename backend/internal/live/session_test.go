package live

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/sessionmonitor"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

func newSession(log EventLog, delivered ...string) *Session {
	given := map[string]bool{}
	for _, id := range delivered {
		given[id] = true
	}
	return NewSession(&agent.Session{SessionID: "s1"}, &Recorder{Log: log, SessionID: "s1", Meta: domain.EventMeta{NodeID: "n", HostOS: "linux"}}, given)
}

// told remembers which turns were told.
type told struct {
	mu    sync.Mutex
	lines []string
}

func (l *told) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

func open(t *testing.T, session *Session) (*Sessions, *told) {
	t.Helper()
	heard := &told{}
	sessions := New(Options{
		Load:    func(string) (*Session, error) { return session, nil },
		Resume:  func(context.Context, *Session) (model.StopReason, error) { return model.StopEndTurn, nil },
		Started: func(id string) { heard.add("started " + id) },
		Settled: func(id string, asked bool, stop model.StopReason, err error) {
			line := "settled " + string(stop)
			if err != nil {
				line = "failed " + err.Error()
			}
			if !asked {
				line += " unasked"
			}
			heard.add(line)
		},
	})
	t.Cleanup(sessions.Stop)
	if _, err := sessions.Get("s1"); err != nil {
		t.Fatal(err)
	}
	return sessions, heard
}

var note = sessionmonitor.Delivery{
	Phase: sessionmonitor.PhaseInitial, ModelType: "decision", Model: "direct:openai/judge",
	Content: "Use tabs.", UnitIDs: []string{"u1"}, DurationMS: 12,
}

func TestANoteIsGivenOnlyToATurnAndRemembered(t *testing.T) {
	log := &kept{}
	session := newSession(log, "u0")
	sessions, _ := open(t, session)
	if taken, err := session.Deliver(note); taken || err != nil || len(log.events) != 0 {
		t.Fatalf("a note was delivered while no turn was running: %v, %v", taken, err)
	}
	if _, err := sessions.Turn(session, func(context.Context) (model.StopReason, error) {
		if taken, err := session.Deliver(note); !taken || err != nil {
			t.Errorf("the note was not delivered: %v", err)
		}
		given := session.TakeSupplements()
		if len(given) != 1 || given[0].Origin != model.OriginMemory || !strings.Contains(given[0].Text, "Use tabs.") {
			t.Errorf("given = %+v", given)
		}
		return model.StopEndTurn, nil
	}); err != nil {
		t.Fatal(err)
	}
	if known := session.KnownMemories(); !known["u0"] || !known["u1"] || len(log.events) != 1 {
		t.Fatalf("known = %v, events = %+v", known, log.events)
	}
}

func TestAMemoryTheAgentLookedUpIsKnown(t *testing.T) {
	session := newSession(&kept{}, "u0")
	sink := session.Sink(func(string, string, any) {})
	for tool, text := range map[string]string{
		"memory_search": `{"units":[{"id":"u1","content":"see \"id\":\"u8\""},{"id":"u2","content":"cut o`,
		"memory_get":    `{"unit":{"id":"u3","sources":[{"event_id":"e1"}]}}`,
		"read":          `{"id":"u9"}`,
	} {
		if err := sink.Record(context.Background(), session.Owned(), agent.Event{Kind: agent.EventToolResult, ToolCallID: "c1", ToolName: tool, ToolStatus: "completed", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if known := session.KnownMemories(); len(known) != 4 || !known["u0"] || !known["u1"] || !known["u2"] || !known["u3"] {
		t.Fatalf("known = %v", known)
	}
}

func TestASessionTakesWordsAndChangesOnlyWhenTheyCanCount(t *testing.T) {
	session := newSession(&kept{})
	sessions, heard := open(t, session)
	level := func(value string) error {
		return session.Change(func(stored *agent.Session) error {
			stored.ThinkingLevel = value
			if value == "wrong" {
				return errors.New("no such level")
			}
			return nil
		})
	}
	if session.Steer("early") {
		t.Fatal("words were taken without a turn")
	}
	if err := level("high"); err != nil {
		t.Fatal(err)
	}
	if err := level("wrong"); err == nil || session.View().ThinkingLevel != "high" {
		t.Fatalf("a refused change was kept: %q", session.View().ThinkingLevel)
	}
	_, err := sessions.Turn(session, func(ctx context.Context) (model.StopReason, error) {
		if _, err := sessions.Turn(session, nil); err == nil {
			t.Error("two turns at once")
		}
		if err := level("low"); err == nil {
			t.Error("the running turn was changed")
		}
		if sessions.Idle() || sessions.Status("s1") != domain.SessionActive {
			t.Error("the running turn does not show")
		}
		if !session.Steer("wait") || !session.GoesOn() || len(session.TakeSteering()) != 1 {
			t.Error("the words did not reach the turn")
		}
		if session.GoesOn() || session.Steer("late") {
			t.Error("words were taken that nobody reads any more")
		}
		session.Cancel()
		return model.StopCancelled, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || !sessions.Idle() || sessions.Status("s1") != domain.SessionIdle {
		t.Fatalf("after the turn: %v", err)
	}
	if got := strings.Join(heard.lines, ", "); got != "started s1, failed context canceled" {
		t.Fatalf("told %s", got)
	}
}

func TestADecisionIsForTheQuestionThatWasShown(t *testing.T) {
	sessions, _ := open(t, newSession(&kept{}))
	key, err := trust.OpenKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sign := func(command string) trust.Signed {
		signed, err := key.Sign(trust.PurposePermission, map[string]any{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	shown := sign("ls")
	ask, done := sessions.Ask("s1", "r1", shown)
	if sessions.Status("s1") != domain.SessionAwaitingApproval || len(sessions.Waiting("other")) != 0 {
		t.Fatal("the question does not wait in its session")
	}
	other := sign("rm")
	for name, taken := range map[string]bool{
		"another question":   sessions.Decide("s1", "r1", other.Digest(), approval.DecisionAllowOnce),
		"another session":    sessions.Decide("s2", "r1", shown.Digest(), approval.DecisionAllowOnce),
		"no real decision":   sessions.Decide("s1", "r1", shown.Digest(), "allow_always"),
		"another request id": sessions.Decide("s1", "r2", shown.Digest(), approval.DecisionAllowOnce),
	} {
		if taken {
			t.Errorf("%s was decided", name)
		}
	}
	if !sessions.Decide("s1", "r1", shown.Digest(), approval.DecisionRejectOnce) {
		t.Fatal("the decision was not taken")
	}
	// The first answer holds.
	sessions.AllowAll()
	if got := <-ask.Answer(); got.Decision != approval.DecisionRejectOnce || got.DecidedBy != "user" {
		t.Fatalf("answer = %+v", got)
	}
	done()
	if len(sessions.Waiting("")) != 0 || sessions.Status("s1") != domain.SessionIdle {
		t.Fatal("an answered question still waits")
	}
}
