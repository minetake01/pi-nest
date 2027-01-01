package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
)

func TestADecisionIsTriedAgainAndRecordedBesideTheConversation(t *testing.T) {
	var tries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if tries.Add(1) == 1 {
			http.Error(w, "overloaded", http.StatusServiceUnavailable)
			return
		}
		choice := "no_loss"
		if strings.Contains(string(body), "Command: rm") {
			choice = "local_loss"
		}
		usage := `,"usage":{"input_tokens":40,"output_tokens":1}`
		if tries.Load() > 2 {
			usage = ""
		}
		_, _ = w.Write([]byte(`{"answers":[{"name":"decision","type":"choice","choice":"` + choice + `"}]` + usage + `}`))
	}))
	defer server.Close()
	rt := newNode(t, server.URL)
	ctx := context.Background()
	created, err := rt.handleRequest(ctx, "sessions.create", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	session := created.(map[string]any)["session_id"].(string)
	mustRequest(t, rt, "nodes.update_settings", `{"approval_mode":"auto_safe","judge_model":"direct:openai-compatible/judge"}`)

	result, err := rt.Authorize(ctx, approval.Request{SessionID: session, RequestID: "a", ToolName: "bash", Command: "ls"})
	if err != nil || result.Decision != approval.DecisionAllowOnce {
		t.Fatalf("result = %+v, %v", result, err)
	}
	asking, cancel := context.WithCancel(ctx)
	go func() {
		for len(rt.live.Waiting("")) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	if result, _ := rt.Authorize(asking, approval.Request{SessionID: session, RequestID: "b", ToolName: "bash", Command: "rm -r x"}); result.Decision == approval.DecisionAllowOnce {
		t.Fatalf("result = %+v", result)
	}

	events, err := rt.recordDB.ReadEvents(ctx, recorddb.EventQuery{SessionID: &session, Kinds: []string{"side_usage"}})
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %+v, %v", events, err)
	}
	known, unknown := mustJSON(t, events[0].Payload), mustJSON(t, events[1].Payload)
	if !strings.Contains(known, `"input_tokens":40`) || !strings.Contains(known, `"purpose":"approval"`) || !strings.Contains(unknown, `"input_tokens":null`) {
		t.Fatalf("recorded %s and %s", known, unknown)
	}
	activity, err := rt.recordDB.SessionActivity(ctx, session)
	if err != nil || len(activity) != 2 || activity[0].Kind != "side_usage" {
		t.Fatalf("activity = %+v, %v", activity, err)
	}
}

func TestAnEarlyVerdictIsOnlyForTheModeAndTheJudgeOfNow(t *testing.T) {
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = w.Write([]byte(`{"answers":[{"name":"decision","type":"choice","choice":"no_loss"}]}`))
	}))
	defer server.Close()
	rt := newNode(t, server.URL)
	ctx := context.Background()
	created, err := rt.handleRequest(ctx, "sessions.create", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	request := approval.Request{SessionID: created.(map[string]any)["session_id"].(string), RequestID: "a", ToolName: "bash", Command: "ls"}
	mustRequest(t, rt, "nodes.update_settings", `{"approval_mode":"supervised","judge_model":"direct:openai-compatible/one"}`)
	if verdict := rt.JudgeEarly(ctx, request); verdict != nil || asked.Load() != 0 {
		t.Fatalf("judged although a person decides: %+v", verdict)
	}
	mustRequest(t, rt, "nodes.update_settings", `{"approval_mode":"auto_safe"}`)
	if request.Verdict = rt.JudgeEarly(ctx, request); request.Verdict == nil || !request.Verdict.Safe {
		t.Fatalf("verdict = %+v", request.Verdict)
	}
	for want, judge := range map[int32]string{1: "one", 2: "two"} {
		asked.Store(1)
		mustRequest(t, rt, "nodes.update_settings", `{"judge_model":"direct:openai-compatible/`+judge+`"}`)
		if result, err := rt.Authorize(ctx, request); err != nil || result.Decision != approval.DecisionAllowOnce || asked.Load() != want {
			t.Errorf("%s: result = %+v, %v, asked %d times", judge, result, err, asked.Load())
		}
	}
}
