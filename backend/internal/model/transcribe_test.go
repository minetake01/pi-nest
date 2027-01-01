package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

var spokenTerms = []Term{{Text: "Pod Harness", Reading: "ポッドハーネス"}, {Text: "createSignal"}}

func TestGoogleTranscribesWithTheSmartModeAndTheVocabulary(t *testing.T) {
	var sent struct {
		GenerationConfig struct {
			AudioTranscriptionConfig map[string]any `json:"audioTranscriptionConfig"`
		} `json:"generationConfig"`
	}
	answer := `{"candidates":[{"content":{"parts":[{"text":"直して","audioTranscription":{"text":"直して"}},{"text":"ください","audioTranscription":{"text":"ください"}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":4,"totalTokenCount":54}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models/gemini-transcribe-1:generateContent" {
			t.Errorf("path = %s", r.URL.Path)
		}
		sent.GenerationConfig.AudioTranscriptionConfig = nil
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	client, err := NewGoogle(context.Background(), GoogleConfig{APIKey: "k", BaseURL: server.URL, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	request := TranscriptionRequest{Model: "gemini-transcribe-1", Audio: []byte("RIFF"), Language: "ja", Terms: spokenTerms, Smart: true, SourceText: "元の文"}
	text, used, err := client.Transcribe(context.Background(), request)
	if err != nil || text != "直してください" || used == nil || used.InputTokens != 50 || used.OutputTokens != 4 {
		t.Fatalf("text = %q, usage = %+v, %v", text, used, err)
	}
	want := map[string]any{"mode": "SMART", "sourceText": "元の文", "languageCodes": []any{"ja-JP"}, "customVocabulary": []any{"Pod Harness", "createSignal"}}
	if got := sent.GenerationConfig.AudioTranscriptionConfig; !reflect.DeepEqual(got, want) {
		t.Fatalf("config = %v", got)
	}
	// Source text is an error for the API in the other mode.
	request.Smart = false
	if _, _, err := client.Transcribe(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := sent.GenerationConfig.AudioTranscriptionConfig; got["mode"] != "VERBATIM" || got["sourceText"] != nil {
		t.Fatalf("config = %v", got)
	}
	// "Delete everything" leaves no text, which is not a failure.
	answer = `{"candidates":[{"content":{"parts":[{"audioTranscription":{}}]},"finishReason":"STOP"}]}`
	if text, used, err := client.Transcribe(context.Background(), request); err != nil || text != "" || used != nil {
		t.Fatalf("text = %q, usage = %+v, %v", text, used, err)
	}
	answer = `{"candidates":[{"content":{"parts":[{"text":"half"}]},"finishReason":"MAX_TOKENS"}]}`
	if _, _, err := client.Transcribe(context.Background(), request); err == nil {
		t.Fatal("half a transcription passed for a whole one")
	}
}

func TestSpokenPartsAreJoinedTheWayTheirScriptIsWritten(t *testing.T) {
	for _, item := range [][3]string{{"Hello", "world", "Hello world"}, {"直して", "ください", "直してください"}, {"", "a", "a"}, {"a\n", "b", "a\nb"}} {
		if got := joinSpoken(item[0], item[1]); got != item[2] {
			t.Errorf("%q + %q = %q", item[0], item[1], got)
		}
	}
}

func TestEachOpenAIModelGetsTheContextItKnows(t *testing.T) {
	var form map[string][]string
	usage := `{"type":"tokens","input_tokens":14,"output_tokens":3,"total_tokens":17}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		form = r.MultipartForm.Value
		if len(r.MultipartForm.File["file"]) != 1 {
			t.Error("no file")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":" ok ","usage":` + usage + `}`))
	}))
	defer server.Close()
	client, err := NewOpenAICompatible(OpenAICompatibleConfig{BaseURL: server.URL, APIKey: "k", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	terms := append([]Term{{Text: "a<b"}}, spokenTerms...)
	for id, want := range map[string]map[string][]string{
		"gpt-transcribe": {"keywords[]": {"Pod Harness", "createSignal"}, "languages[]": {"ja"}, "language": nil,
			"prompt": {"Instructions dictated to a coding agent. Pod Harness（ポッドハーネス）"}},
		"qwen3-asr-0.6b": {"language": {"ja"}, "keywords[]": nil, "prompt": {"読み: ポッドハーネスはPod Harness\n用語: a<b、Pod Harness、createSignal"}},
		"whisper-1":      {"language": {"ja"}, "keywords[]": nil, "prompt": {"a<b, Pod Harness, createSignal."}},
	} {
		text, used, err := client.Transcribe(context.Background(), TranscriptionRequest{Model: id, Audio: []byte("RIFF"), Language: "ja", Terms: terms})
		if err != nil || text != "ok" || used == nil || *used != (Usage{InputTokens: 14, OutputTokens: 3, TotalTokens: 17}) {
			t.Fatalf("%s: %q, usage = %+v, %v", id, text, used, err)
		}
		for key, value := range want {
			if !reflect.DeepEqual(form[key], value) {
				t.Errorf("%s: %s = %q, want %q", id, key, form[key], value)
			}
		}
	}
	// Some models are charged by the length of the speech.
	usage = `{"type":"duration","seconds":12}`
	if _, used, err := client.Transcribe(context.Background(), TranscriptionRequest{Model: "whisper-1", Audio: []byte("RIFF")}); err != nil || used != nil {
		t.Fatalf("usage = %+v, %v", used, err)
	}
}
