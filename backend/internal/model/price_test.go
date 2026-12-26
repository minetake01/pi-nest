package model

import (
	"math"
	"testing"
)

func TestACallCostsWhatItsTokensCostEach(t *testing.T) {
	catalog, err := ParseCatalog([]byte(`{"openai":{"models":{
		"tiered":{"id":"tiered","cost":{"input":2,"output":10,"cache_read":0.2,"cache_write":2.5,
			"tiers":[{"input":4,"output":15,"cache_read":0.4,"cache_write":5,"tier":{"type":"context","size":272000}}]}},
		"plain":{"id":"plain","cost":{"input":1,"output":3}},
		"thinker":{"id":"thinker","cost":{"input":1,"output":3,"reasoning":5}},
		"unpriced":{"id":"unpriced"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(catalog)
	price := func(backend Backend, provider, id string) *Price {
		return registry.Price(Reference{Backend: backend, Provider: provider, Model: id})
	}
	for name, test := range map[string]struct {
		model string
		usage Usage
		want  float64
	}{
		"the cached part of the input is cheaper":   {"tiered", Usage{InputTokens: 100_000, CacheReadTokens: 60_000, CacheWriteTokens: 10_000, OutputTokens: 1_000}, 0.06 + 0.012 + 0.025 + 0.01},
		"a long context has its own price":          {"tiered", Usage{InputTokens: 300_000, OutputTokens: 1_000}, 1.2 + 0.015},
		"cache without a price costs like input":    {"plain", Usage{InputTokens: 1_000_000, CacheReadTokens: 500_000}, 1},
		"thinking with a price of its own takes it": {"thinker", Usage{OutputTokens: 1_000_000, ReasoningTokens: 400_000}, 1.8 + 2},
	} {
		if got := price(BackendDirect, ProviderOpenAI, test.model).Cost(test.usage); math.Abs(got-test.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
	if price(BackendDirect, ProviderOpenAI, "unpriced") != nil || price(BackendDirect, ProviderOpenAICompatible, "plain") != nil {
		t.Error("a price was made up")
	}
	if price(BackendSidecar, ProviderOpenAI, "plain") != nil {
		t.Error("a subscription call was priced")
	}
}
