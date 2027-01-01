package model

import "slices"

const (
	ProviderOpenAI              = "openai"
	ProviderAnthropic           = "anthropic"
	ProviderGoogle              = "google"
	ProviderOpenRouter          = "openrouter"
	ProviderOpenCodeGo          = "opencode-go"
	ProviderFireworks           = "fireworks"
	ProviderOpenAICompatible    = "openai-compatible"
	ProviderAnthropicCompatible = "anthropic-compatible"
)

// wire is the format in which a provider is spoken to.
type wire int

const (
	wireOpenAI wire = iota
	wireAnthropic
	wireGoogle
)

// Provider is all that Pod Harness knows of one it calls with an API key.
type Provider struct {
	ID, Name string
	// BaseURL is empty for a custom endpoint: a person says where that is, and it
	// takes headers too.
	BaseURL string
	// CatalogID is its name in models.dev. Without one its models have to be
	// described by hand, or they are called without restrictions.
	CatalogID string
	// Transcription is nil for a provider that cannot turn speech into text.
	Transcription *Transcription

	wire    wire
	headers map[string]string
	// sessionHeader is where it demands the conversation of every call.
	sessionHeader string
	// decisions is nil for a provider without the decisions interface.
	decisions *decisions
}

func (p Provider) Custom() bool { return p.BaseURL == "" }

// Transcription is how a provider turns speech into text. Model is one known to
// do it, empty for an endpoint that cannot say which it has.
type Transcription struct {
	Model, Name string
	// Smart says that it can tidy up what was said, and change a text as told.
	Smart bool
}

// decisions is where the models that answer decision questions are found.
type decisions struct {
	// systemOne says that the endpoint speaks TypeSafe's format, not OpenAI's.
	systemOne bool
	// documented is the one the documentation names, where no list tells.
	documented struct{ id, name string }
	// list is the path that lists them, among others unless only says which type
	// counts.
	list, only string
}

// Providers are in the order in which a person chooses from them.
var Providers = []Provider{
	{
		ID: ProviderOpenAI, Name: "OpenAI", BaseURL: "https://api.openai.com/v1", CatalogID: "openai",
		Transcription: &Transcription{Model: "gpt-transcribe", Name: "GPT-Transcribe"},
		decisions:     &decisions{documented: struct{ id, name string }{"gpt-6-luna", "GPT-6 Luna"}},
	},
	{ID: ProviderAnthropic, Name: "Anthropic", BaseURL: "https://api.anthropic.com", CatalogID: "anthropic", wire: wireAnthropic},
	{
		ID: ProviderGoogle, Name: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/", CatalogID: "google", wire: wireGoogle,
		Transcription: &Transcription{Model: "gemini-transcribe-1", Name: "Gemini Transcribe 1", Smart: true},
	},
	{
		ID: ProviderOpenRouter, Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", CatalogID: "openrouter",
		decisions: &decisions{systemOne: true, list: "/models?output_modalities=decisions"},
	},
	{
		ID: ProviderOpenCodeGo, Name: "OpenCode Go", BaseURL: "https://opencode.ai/inference/go/openai/v1", CatalogID: "opencode-go",
		// It asks clients not to call under an SDK's name.
		headers:       map[string]string{"User-Agent": "pod-harness"},
		sessionHeader: "x-opencode-session",
		decisions:     &decisions{list: "/models", only: "decision"},
	},
	{
		ID: ProviderFireworks, Name: "Fireworks", BaseURL: "https://api.fireworks.ai/inference/v1", CatalogID: "fireworks-ai",
		decisions: &decisions{documented: struct{ id, name string }{"accounts/fireworks/models/rune", "Rune"}},
	},
	// A custom endpoint cannot say which decision models it has.
	{ID: ProviderOpenAICompatible, Name: "OpenAI-compatible", Transcription: &Transcription{}, decisions: &decisions{}},
	{ID: ProviderAnthropicCompatible, Name: "Anthropic-compatible", wire: wireAnthropic},
}

func FindProvider(id string) (Provider, bool) {
	index := slices.IndexFunc(Providers, func(provider Provider) bool { return provider.ID == id })
	if index < 0 {
		return Provider{}, false
	}
	return Providers[index], true
}

// provider is what is called for the reference. A model of the sidecar is
// called through that, whatever provider it is of.
func (r Reference) provider() (Provider, bool) {
	if r.Backend != BackendDirect {
		return Provider{}, false
	}
	return FindProvider(r.Provider)
}

// catalogID is where models.dev describes the reference. A provider without one
// never borrows another's data.
func (r Reference) catalogID() (string, bool) {
	provider, ok := FindProvider(r.Provider)
	return provider.CatalogID, ok && provider.CatalogID != ""
}
