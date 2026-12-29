package runtime

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
)

func voiceRuntime(t *testing.T) *Runtime {
	t.Helper()
	rt := settingsRuntime(t, t.TempDir())
	rt.openVoice()
	t.Cleanup(rt.voice.Close)
	return rt
}

func TestSpeechReachesTheChosenModelWithTheWordsOfThePersonFirst(t *testing.T) {
	prompt := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		prompt = r.FormValue("prompt")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"heard"}`))
	}))
	defer server.Close()
	rt := voiceRuntime(t)
	if got := mustRequest(t, rt, "nodes.voice_prepare", `{}`); !strings.Contains(got, `"ready":false`) {
		t.Fatalf("prepare without a model = %s", got)
	}
	mustRequest(t, rt, "nodes.set_provider", `{"provider":"openai-compatible","base_url":"`+server.URL+`"}`)
	mustRequest(t, rt, "nodes.voice_save", `{"model":"direct:openai-compatible/whisper","language":"ja","smart":true,"terms":[{"text":" PiNest "},{"text":" "}]}`)
	if got := mustRequest(t, rt, "nodes.voice_prepare", `{}`); got != `{"edits":false,"ready":true}` {
		t.Fatalf("prepare = %s", got)
	}
	wav := base64.StdEncoding.EncodeToString(append([]byte("RIFF"), make([]byte, 60)...))
	got := mustRequest(t, rt, "nodes.voice_transcribe", `{"audio":"`+wav+`","terms":[{"text":"pinest"},{"text":"Hub"}]}`)
	if got != `{"text":"heard"}` || prompt != "PiNest, Hub." {
		t.Fatalf("answer = %s, prompt = %q", got, prompt)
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
	for _, want := range []string{"SolidJS", "WebView2", "modelhost", "PiNest"} {
		if !strings.Contains(raw, `"`+want+`"`) {
			t.Errorf("%s is missing in %s", want, raw)
		}
	}
	if strings.Contains(raw, "toolNoise") {
		t.Errorf("output of a tool is among %s", raw)
	}
}
