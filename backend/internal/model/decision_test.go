package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// decisionFactory has a key for the providers and answers their requests.
func decisionFactory(answer func(r *http.Request, body map[string]any) string, providers ...string) *Factory {
	settings := &Settings{Providers: map[string]ProviderCredential{}}
	for _, provider := range providers {
		settings.Providers[provider] = ProviderCredential{APIKey: "sk-test"}
	}
	return NewFactory(FactoryConfig{Settings: settings, HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := map[string]any{}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer(r, body)))}, nil
	})}})
}

func TestChooseSpeaksTheFormatOfTheProvider(t *testing.T) {
	question := DecisionQuestion{Input: "evidence", Instructions: "which?", Choices: []DecisionChoice{{"a", "first"}, {"b", "second"}}}
	for _, test := range []struct{ provider, url, request, response string }{
		{
			ProviderOpenCodeGo, "https://opencode.ai/inference/go/openai/v1/decisions",
			`{"model":"judge","input":"evidence","questions":[{"type":"choice","name":"decision","instructions":"which?","choices":[{"value":"a","description":"first"},{"value":"b","description":"second"}]}]}`,
			`{"answers":[{"name":"decision","type":"choice","choice":"b","confidence":0.9}],"usage":{"input_tokens":70,"output_tokens":2}}`,
		},
		{
			ProviderOpenRouter, "https://openrouter.ai/api/v1/decisions",
			`{"model":"judge","state":"evidence","questions":{"decision":{"type":"choice","instructions":"which?","criteria":{"a":"first","b":"second"}}}}`,
			`{"answers":{"decision":{"type":"choice","choice":"b","confidence":0.9}}}`,
		},
	} {
		factory := decisionFactory(func(r *http.Request, body map[string]any) string {
			var want map[string]any
			_ = json.Unmarshal([]byte(test.request), &want)
			if r.URL.String() != test.url || r.Header.Get("Authorization") != "Bearer sk-test" || !reflect.DeepEqual(body, want) {
				t.Errorf("%s: %s %v", test.provider, r.URL, body)
			}
			return test.response
		}, test.provider)
		client, err := factory.DecisionClient(Reference{BackendDirect, test.provider, "judge"})
		if err != nil {
			t.Fatal(err)
		}
		answer, err := client.Choose(context.Background(), question)
		if err != nil || answer.Choice != "b" || answer.Confidence == nil || *answer.Confidence != 0.9 ||
			(answer.Usage == nil) != (test.provider == ProviderOpenRouter) || (answer.Usage != nil && answer.Usage.TotalTokens != 72) {
			t.Errorf("%s: %+v, %v", test.provider, answer, err)
		}
	}
}

func TestADecisionModelIsShownImages(t *testing.T) {
	question := DecisionQuestion{Input: "evidence", Images: []Image{{MIMEType: "image/png", Data: []byte("abc")}}, Choices: []DecisionChoice{{"a", "first"}}}
	asked := 0
	factory := decisionFactory(func(_ *http.Request, body map[string]any) string {
		asked++
		var want any
		_ = json.Unmarshal([]byte(`[{"role":"user","content":[{"type":"input_text","text":"evidence"},{"type":"input_image","image_url":"data:image/png;base64,YWJj"}]}]`), &want)
		if !reflect.DeepEqual(body["input"], want) {
			t.Errorf("input = %v", body["input"])
		}
		return `{"answers":[{"name":"decision","type":"choice","choice":"a"}]}`
	}, ProviderOpenCodeGo, ProviderOpenRouter)
	for provider, takes := range map[string]bool{ProviderOpenCodeGo: true, ProviderOpenRouter: false} {
		client, err := factory.DecisionClient(Reference{BackendDirect, provider, "judge"})
		if err != nil {
			t.Fatal(err)
		}
		if answer, err := client.Choose(context.Background(), question); (err == nil) != takes {
			t.Errorf("%s: %+v, %v", provider, answer, err)
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
}

func TestChooseAcceptsOnlyAnOfferedChoice(t *testing.T) {
	for _, response := range []string{
		`{"answers":{}}`,
		`{"answers":{"decision":{"type":"refusal"}}}`,
		`{"answers":{"decision":{"type":"choice","choice":"c"}}}`,
	} {
		factory := decisionFactory(func(*http.Request, map[string]any) string { return response }, ProviderOpenRouter)
		client, err := factory.DecisionClient(Reference{BackendDirect, ProviderOpenRouter, "judge"})
		if err != nil {
			t.Fatal(err)
		}
		if answer, err := client.Choose(context.Background(), DecisionQuestion{Choices: []DecisionChoice{{"a", ""}}}); err == nil {
			t.Errorf("%s gave %+v", response, answer)
		}
	}
}

func TestDecisionModelsLeavesOutWhatCannotDecide(t *testing.T) {
	factory := decisionFactory(func(*http.Request, map[string]any) string {
		return `{"data":[{"id":"glm","name":"GLM","type":"chat"},{"id":"jev","name":"Jev","type":"decision","modalities":{"input":["text","image/png"]}},{"id":"old","type":"decision","modalities":{"input":["text"]}}]}`
	}, ProviderOpenCodeGo, ProviderAnthropic)
	models, err := factory.DecisionModels(context.Background())
	jev, old := Reference{BackendDirect, ProviderOpenCodeGo, "jev"}, Reference{BackendDirect, ProviderOpenCodeGo, "old"}
	want := []DecisionModel{{jev, "Jev", true}, {old, "old", false}}
	if err != nil || !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, %v", models, err)
	}
	for reference, want := range map[Reference]bool{jev: true, old: false, {BackendDirect, ProviderOpenCodeGo, "unheard-of"}: false} {
		if images, err := factory.DecidesOnImages(context.Background(), reference); err != nil || images != want {
			t.Errorf("%s looks at images: %t, %v", reference, images, err)
		}
	}
	if _, err := factory.DecisionClient(Reference{BackendDirect, ProviderAnthropic, "claude"}); err == nil {
		t.Fatal("Anthropic has no decisions interface")
	}
}
