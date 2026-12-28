package model

import (
	"reflect"
	"slices"
	"testing"
)

func thinkingCatalog(t *testing.T, provider, options string) Capabilities {
	t.Helper()
	catalog, err := ParseCatalog([]byte(`{"` + provider + `":{"models":{"m":{"id":"m","reasoning":true,"reasoning_options":` + options + `}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	info, _ := catalog.Lookup(provider, "m")
	return info.Capabilities
}

func TestAModelOffersTheLevelsTheCatalogNames(t *testing.T) {
	all := ThinkingLevels
	for _, test := range []struct {
		options string
		want    []string
	}{
		{`[{"type":"effort","values":["low","medium","high"]}]`, []string{"low", "medium", "high"}},
		{`[{"type":"effort","values":["none","low","high","max"]}]`, []string{"off", "low", "high", "max"}},
		{`[{"type":"toggle"},{"type":"effort","values":["high","max"]}]`, []string{"off", "high", "max"}},
		{`[{"type":"budget_tokens","min":128,"max":32768}]`, all[1:]},
		{`[{"type":"budget_tokens","min":0}]`, all},
		{`[]`, all},
		{`[{"type":"toggle"}]`, all},
	} {
		reference := Reference{BackendDirect, ProviderOpenAI, "m"}
		if got := thinkingCatalog(t, "openai", test.options).ThinkingLevelsOf(reference); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s offers %v, want %v", test.options, got, test.want)
		}
	}
	if got := thinkingCatalog(t, "google", `[]`).ThinkingLevelsOf(Reference{BackendDirect, ProviderGoogle, "gemini-new"}); slices.Contains(got, ThinkingOff) {
		t.Errorf("a Gemini that always thinks offers %v", got)
	}
}

func TestAChosenLevelIsFittedToTheModel(t *testing.T) {
	reference := Reference{BackendDirect, ProviderOpenAI, "m"}
	for _, test := range []struct{ options, level, want string }{
		{`[{"type":"effort","values":["low","medium","high"]}]`, "max", "high"},
		{`[{"type":"effort","values":["low","medium","high"]}]`, "off", "low"},
		{`[{"type":"effort","values":["low","high","max"]}]`, "medium", "low"},
		{`[{"type":"effort","values":["none","high"]}]`, "low", "high"},
		{`[{"type":"effort","values":["none","high"]}]`, "off", "off"},
		{`[]`, "xhigh", "xhigh"},
		{`[]`, "", ""},
	} {
		if got := thinkingCatalog(t, "openai", test.options).FitThinking(reference, test.level); got != test.want {
			t.Errorf("%s at %q = %q, want %q", test.options, test.level, got, test.want)
		}
	}
	if got := (Capabilities{}).FitThinking(reference, "high"); got != "" {
		t.Errorf("a model that does not think is asked for %q", got)
	}
}

func TestGeminiNeverThinksLessAtAHigherLevel(t *testing.T) {
	order := []string{"MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH"}
	least, tokens := -1, int32(-1)
	for _, level := range ThinkingLevels[1:] {
		config, err := googleThinking("gemini-4-neon", level)
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.Index(order, string(config.ThinkingLevel)); at < least || at < 0 {
			t.Errorf("%s asks for %s, less than the level below it", level, config.ThinkingLevel)
		} else {
			least = at
		}
		if config, err = googleThinking("gemini-2.5-flash", level); err != nil || *config.ThinkingBudget <= tokens {
			t.Errorf("%s asks gemini-2.5-flash for %v, %v", level, config, err)
		}
		tokens = *config.ThinkingBudget
	}
	for model, want := range map[string]int32{"gemini-2.5-flash": 0, "gemini-2.5-pro": 128} {
		if config, err := googleThinking(model, ThinkingOff); err != nil || *config.ThinkingBudget != want || config.IncludeThoughts {
			t.Errorf("%s at off = %+v, %v", model, config, err)
		}
	}
}
