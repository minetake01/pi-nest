package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type ProviderCredential struct {
	APIKey  string            `json:"api_key,omitempty"`
	BaseURL string            `json:"base_url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Configured reports whether the node can call the provider with this
// credential. Only a custom endpoint may run without a key.
func (c ProviderCredential) Configured(provider string) bool {
	return c.APIKey != "" || (provider == ProviderOpenAICompatible && c.BaseURL != "")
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

// Save replaces the settings file atomically with owner-only permissions.
func (s *Settings) Save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "models-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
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
