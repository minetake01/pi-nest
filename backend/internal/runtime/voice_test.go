package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
)

func voiceRuntime(t *testing.T) *Runtime {
	t.Helper()
	rt := settingsRuntime(t, t.TempDir())
	rt.openVoice()
	t.Cleanup(rt.voice.Close)
	return rt
}

func TestSpeechReachesTheChosenModelWithTheWordsOfThePersonFirst(t *testing.T) {
	prompt, tries := "", 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		prompt = r.FormValue("prompt")
		if tries++; tries == 1 {
			http.Error(w, "overloaded", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"heard","usage":{"type":"tokens","input_tokens":14,"output_tokens":3,"total_tokens":17}}`))
	}))
	defer server.Close()
	rt := voiceRuntime(t)
	if got := mustRequest(t, rt, "nodes.voice_prepare", `{}`); !strings.Contains(got, `"ready":false`) {
		t.Fatalf("prepare without a model = %s", got)
	}
	mustRequest(t, rt, "nodes.set_provider", `{"provider":"openai-compatible","base_url":"`+server.URL+`"}`)
	mustRequest(t, rt, "nodes.voice_save", `{"model":"direct:openai-compatible/whisper","language":"ja","smart":true,"terms":[{"text":" Pod Harness "},{"text":" "}]}`)
	if got := mustRequest(t, rt, "nodes.voice_prepare", `{}`); got != `{"edits":false,"ready":true}` {
		t.Fatalf("prepare = %s", got)
	}
	wav := base64.StdEncoding.EncodeToString(append([]byte("RIFF"), make([]byte, 60)...))
	got := mustRequest(t, rt, "nodes.voice_transcribe", `{"audio":"`+wav+`","terms":[{"text":"pod harness"},{"text":"Hub"}]}`)
	var answer struct {
		Text string
		Call domain.SideUsagePayload
	}
	if err := json.Unmarshal([]byte(got), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Text != "heard" || prompt != "Pod Harness, Hub." || tries != 2 || answer.Call.InputTokens == nil || *answer.Call.InputTokens != 14 {
		t.Fatalf("answer = %s, prompt = %q after %d tries", got, prompt, tries)
	}
}

func TestTheGUIRecordsWhatHeardTheWordsOfASession(t *testing.T) {
	rt := newNode(t, "http://127.0.0.1:1")
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(mustRequest(t, rt, "sessions.create", `{}`)), &created); err != nil {
		t.Fatal(err)
	}
	mustRequest(t, rt, "sessions.record_speech", `{"session_id":"`+created.SessionID+`","call":{"purpose":"approval","model":"direct:openai/gpt-transcribe","input_tokens":14,"output_tokens":3,"cache_read_tokens":0,"cost_usd":null,"started_at":"2026-12-31T00:00:00.000Z","duration_ms":800}}`)
	if _, err := request(t, rt, "sessions.record_speech", `{"session_id":"`+created.SessionID+`","call":{}}`); err == nil {
		t.Fatal("a call without a model was recorded")
	}
	activity, err := rt.recordDB.SessionActivity(context.Background(), created.SessionID)
	if err != nil || len(activity) != 1 || !strings.Contains(string(activity[0].Payload), `"purpose":"speech"`) {
		t.Fatalf("activity = %+v, %v", activity, err)
	}
}

func TestOnlyAModelThatCanHearIsTaken(t *testing.T) {
	rt := voiceRuntime(t)
	mustRequest(t, rt, "nodes.set_provider", `{"provider":"anthropic","api_key":"k"}`)
	for _, name := range []string{"direct:anthropic/claude", "direct:google/gemini-transcribe-1", "local/qwen3-asr-0.6b", "local/other"} {
		if _, err := request(t, rt, "nodes.voice_save", `{"model":"`+name+`"}`); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	mustRequest(t, rt, "nodes.set_provider", `{"provider":"google","api_key":"k"}`)
	mustRequest(t, rt, "nodes.voice_save", `{"model":"direct:google/gemini-transcribe-1","smart":true}`)
	if got := mustRequest(t, rt, "nodes.voice_prepare", `{}`); got != `{"edits":true,"ready":true}` {
		t.Fatalf("prepare = %s", got)
	}
}

func TestTheWordsOfASessionComeFromItsTalkAndItsFolder(t *testing.T) {
	rt := voiceRuntime(t)
	var err error
	if rt.snapshots, err = snapshot.Open(filepath.Join(rt.config.StateDir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	if rt.sessions, err = agent.OpenSessionStore(filepath.Join(rt.config.StateDir, "sessions"), rt.snapshots); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "README.md"), []byte("Uses `modelhost`."), 0o600); err != nil {
		t.Fatal(err)
	}
	session := agent.NewSession("s1", "node-1", folder, nil, model.Reference{Backend: model.BackendDirect, Provider: "openai", Model: "m"})
	session.Messages = []model.Message{
		{Role: model.RoleUser, Content: []model.Content{model.TextContent("SolidJS を使って")}},
		{Role: model.RoleTool, Content: []model.Content{model.TextContent("toolNoise")}},
	}
	if err := rt.sessions.Save(session); err != nil {
		t.Fatal(err)
	}
	raw := mustRequest(t, rt, "nodes.voice_terms", `{"session_id":"s1","text":"WebView2 は"}`)
	var result struct{ Terms []model.Term }
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SolidJS", "WebView2", "modelhost", "Pod Harness"} {
		if !strings.Contains(raw, `"`+want+`"`) {
			t.Errorf("%s is missing in %s", want, raw)
		}
	}
	if strings.Contains(raw, "toolNoise") {
		t.Errorf("output of a tool is among %s", raw)
	}
}
