package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/atomicfile"
)

// ProviderCredential has a base URL and headers only for a custom endpoint.
type ProviderCredential struct {
	APIKey  string            `json:"api_key,omitempty"`
	BaseURL string            `json:"base_url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Configured reports whether the node can call the provider with this
// credential. A custom endpoint needs its address and may run without a key.
func (c ProviderCredential) Configured(provider string) bool {
	if known, ok := FindProvider(provider); ok && known.Custom() {
		return c.BaseURL != ""
	}
	return c.APIKey != ""
}

// ProviderChange sets what is not nil. What a person was never shown stays that
// way.
type ProviderChange struct {
	APIKey, BaseURL *string
	Headers         *map[string]string
}

// SetProvider changes what is stored of a provider, if it can be called then.
func (s *Settings) SetProvider(id string, change ProviderChange) error {
	provider, ok := FindProvider(id)
	if !ok {
		return unknownProvider(id)
	}
	credential := s.Providers[id]
	if change.APIKey != nil {
		credential.APIKey = strings.TrimSpace(*change.APIKey)
	}
	if change.BaseURL != nil {
		credential.BaseURL = strings.TrimSpace(*change.BaseURL)
	}
	if change.Headers != nil {
		credential.Headers = *change.Headers
	}
	if !provider.Custom() {
		if (change.BaseURL != nil && credential.BaseURL != "") || change.Headers != nil {
			return fmt.Errorf("%s に設定できるのは API キーだけです", provider.Name)
		}
		// What an older version stored there.
		credential.BaseURL, credential.Headers = "", nil
	}
	if credential.BaseURL != "" {
		parsed, err := url.Parse(credential.BaseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return fmt.Errorf("ベース URL は http か https で指定してください: %q", credential.BaseURL)
		}
	}
	if !credential.Configured(id) {
		if provider.Custom() {
			return fmt.Errorf("%s にはベース URL が必要です", provider.Name)
		}
		return fmt.Errorf("%s には API キーが必要です", provider.Name)
	}
	s.Providers[id] = credential
	return nil
}

func (s *Settings) RemoveProvider(id string) error {
	if _, ok := s.Providers[id]; !ok {
		return fmt.Errorf("%q の設定は保存されていません", id)
	}
	delete(s.Providers, id)
	return nil
}

func unknownProvider(id string) error {
	return fmt.Errorf("API を直接呼べるプロバイダーに %q はありません", id)
}

type ManualModel struct {
	Backend      Backend      `json:"backend"`
	Provider     string       `json:"provider"`
	Model        string       `json:"model"`
	Name         string       `json:"name,omitempty"`
	Description  string       `json:"description,omitempty"`
	Capabilities Capabilities `json:"capabilities"`
}

type Settings struct {
	Providers    map[string]ProviderCredential `json:"providers"`
	ManualModels []ManualModel                 `json:"manual_models,omitempty"`
}

func LoadSettings(path string) (*Settings, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Settings{Providers: map[string]ProviderCredential{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read model settings: %w", err)
	}
	var settings Settings
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("parse model settings: %w", err)
	}
	if settings.Providers == nil {
		settings.Providers = map[string]ProviderCredential{}
	}
	return &settings, nil
}

// Save replaces the settings file as a whole, readable by its owner only.
func (s *Settings) Save(path string) error { return atomicfile.WriteJSON(path, s) }

// ChangeSettings edits the file, which more than one program can do.
func ChangeSettings(path string, edit func(*Settings) error) error {
	settings, err := LoadSettings(path)
	if err != nil {
		return err
	}
	if err := edit(settings); err != nil {
		return err
	}
	return settings.Save(path)
}

func (s *Settings) BuildRegistry(catalog *Catalog) (*Registry, error) {
	registry := NewRegistry(catalog)
	if s == nil {
		return registry, nil
	}
	for _, manual := range s.ManualModels {
		reference := Reference{Backend: manual.Backend, Provider: manual.Provider, Model: manual.Model}
		if err := registry.AddManual(reference, ModelInfo{
			ID:           manual.Model,
			Name:         manual.Name,
			Description:  manual.Description,
			Capabilities: manual.Capabilities,
		}); err != nil {
			return nil, fmt.Errorf("manual model %s: %w", reference, err)
		}
	}
	return registry, nil
}
