package voice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

// TestRealLocalModel downloads llama.cpp and the small model into the folder
// POD_HARNESS_VOICE_REAL names, unless they are there, and transcribes the WAV files
// in it. It is skipped otherwise, because that is over a gigabyte.
func TestRealLocalModel(t *testing.T) {
	folder := os.Getenv("POD_HARNESS_VOICE_REAL")
	if folder == "" {
		t.Skip("set POD_HARNESS_VOICE_REAL to use the real program and model")
	}
	const id = "qwen3-asr-0.6b"
	local := Open(filepath.Join(folder, "voice"), func(line string) { t.Log(line) })
	defer local.Close()
	if err := local.Install(id); err != nil {
		t.Fatal(err)
	}
	for local.Status().Installation != nil {
		time.Sleep(200 * time.Millisecond)
	}
	if status := local.Status(); status.Problem != "" || local.Usable(id) != nil {
		t.Fatalf("status = %+v", status)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	began := time.Now()
	if err := local.Prepare(ctx, id); err != nil {
		t.Fatal(err)
	}
	t.Logf("prepared in %s", time.Since(began))
	recordings, _ := filepath.Glob(filepath.Join(folder, "*.wav"))
	if len(recordings) == 0 {
		t.Fatal("no recordings")
	}
	for _, recording := range recordings {
		audio, err := os.ReadFile(recording)
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		text, err := local.Transcribe(ctx, model.TranscriptionRequest{Model: id, Audio: audio, Language: "ja", Terms: []model.Term{
			{Text: "Pod Harness", Reading: "ポッドハーネス"}, {Text: "CLIProxyAPI", Reading: "クリップロキシ"}, {Text: "Composer"}, {Text: "createSignal"}, {Text: "SolidJS"}, {Text: "Session Monitor"},
		}})
		if err != nil || strings.TrimSpace(text) == "" {
			t.Fatalf("%s: %q, %v", recording, text, err)
		}
		t.Logf("%s %s %s", filepath.Base(recording), time.Since(began).Round(time.Millisecond), text)
	}
}
