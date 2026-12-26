package model

// Rates are US dollars per million tokens. A nil rate means the tokens cost
// what the kind they belong to costs: cache like input, thinking like output.
type Rates struct {
	Input      float64  `json:"input"`
	Output     float64  `json:"output"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
	Reasoning  *float64 `json:"reasoning,omitempty"`
}

// PriceTier replaces the rates of a call whose input is larger than its size.
type PriceTier struct {
	Rates
	Tier struct {
		Type string `json:"type"`
		Size int    `json:"size"`
	} `json:"tier"`
}

// Price is what the catalog says a model costs.
type Price struct {
	Rates
	Tiers []PriceTier `json:"tiers,omitempty"`
}

// Cost is the price of one call in US dollars.
func (p *Price) Cost(usage Usage) float64 {
	rates, from := p.Rates, 0
	for _, tier := range p.Tiers {
		if tier.Tier.Type == "context" && usage.InputTokens > tier.Tier.Size && tier.Tier.Size >= from {
			rates, from = tier.Rates, tier.Tier.Size
		}
	}
	or := func(rate *float64, fallback float64) float64 {
		if rate == nil {
			return fallback
		}
		return *rate
	}
	plainInput := usage.InputTokens - usage.CacheReadTokens - usage.CacheWriteTokens
	plainOutput := usage.OutputTokens - usage.ReasoningTokens
	return (float64(plainInput)*rates.Input +
		float64(usage.CacheReadTokens)*or(rates.CacheRead, rates.Input) +
		float64(usage.CacheWriteTokens)*or(rates.CacheWrite, rates.Input) +
		float64(plainOutput)*rates.Output +
		float64(usage.ReasoningTokens)*or(rates.Reasoning, rates.Output)) / 1_000_000
}

// Price is nil when nothing is charged per token, as for a subscription, or
// when the catalog does not know the price.
func (r *Registry) Price(ref Reference) *Price {
	if ref.Backend != BackendDirect || r.catalog == nil {
		return nil
	}
	providerID, ok := CatalogProviderID(ref.Provider)
	if !ok {
		return nil
	}
	return r.catalog.providers[providerID].Models[ref.Model].Cost
}
