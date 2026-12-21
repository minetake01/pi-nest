package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

type ProviderCredential struct {
	APIKey  string            `json:"api_key,omitempty"`
	BaseURL string            `json:"base_url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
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
	JudgeModel   *Reference                    `json:"judge_model,omitempty"`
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
