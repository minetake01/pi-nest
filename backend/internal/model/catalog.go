package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
)

const maxCatalogBytes = 64 << 20

type Capabilities struct {
	Tools           bool `json:"tools"`
	Images          bool `json:"images"`
	Thinking        bool `json:"thinking"`
	ContextWindow   int  `json:"context_window"`
	MaxOutputTokens int  `json:"max_output_tokens"`
	// ReasoningReplay says whether the model takes its earlier thinking
	// back. nil means it does, for the model that made it. The catalog says
	// nothing about it; a model defined by hand can refuse it.
	ReasoningReplay *bool `json:"reasoning_replay,omitempty"`
	// ThinkingLevels are those the catalog names; empty when it names none.
	ThinkingLevels []string `json:"-"`
}

type ModelInfo struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Description  string       `json:"description,omitempty"`
	Capabilities Capabilities `json:"capabilities"`
}

type Model struct {
	Reference Reference
	Info      ModelInfo
	// Manual marks what a person entered, as opposed to a catalog entry.
	Manual bool
}

type Catalog struct {
	providers map[string]catalogProvider
}

type catalogProvider struct {
	ID     string                  `json:"id"`
	Name   string                  `json:"name"`
	Models map[string]catalogModel `json:"models"`
}

type catalogModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Attachment  bool   `json:"attachment"`
	Reasoning   bool   `json:"reasoning"`
	// ReasoningOptions say how the model can be told to think.
	ReasoningOptions []reasoningOption `json:"reasoning_options,omitempty"`
	ToolCall         bool              `json:"tool_call"`
	Modalities       struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Cost *Price `json:"cost,omitempty"`
}

func ParseCatalog(data []byte) (*Catalog, error) {
	var providers map[string]catalogProvider
	if err := json.Unmarshal(data, &providers); err != nil {
		return nil, fmt.Errorf("parse models.dev catalog: %w", err)
	}
	if len(providers) == 0 {
		return nil, fmt.Errorf("models.dev catalog is empty")
	}
	return &Catalog{providers: providers}, nil
}

func LoadCatalogFile(path string) (*Catalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read models.dev catalog: %w", err)
	}
	return ParseCatalog(data)
}

func FetchCatalog(ctx context.Context, url string, client *http.Client) (*Catalog, error) {
	if client == nil {
		client = http.DefaultClient
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build models.dev catalog request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch models.dev catalog: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("fetch models.dev catalog: HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read models.dev catalog response: %w", err)
	}
	if len(data) > maxCatalogBytes {
		return nil, fmt.Errorf("models.dev catalog exceeds %d bytes", maxCatalogBytes)
	}
	return ParseCatalog(data)
}

func (c *Catalog) Lookup(providerID, modelID string) (ModelInfo, bool) {
	provider, ok := c.providers[providerID]
	if !ok {
		return ModelInfo{}, false
	}
	model, ok := provider.Models[modelID]
	if !ok {
		return ModelInfo{}, false
	}
	return modelInfo(model), true
}

func (c *Catalog) Models(providerID string) []ModelInfo {
	provider, ok := c.providers[providerID]
	if !ok {
		return nil
	}
	result := make([]ModelInfo, 0, len(provider.Models))
	for _, model := range provider.Models {
		result = append(result, modelInfo(model))
	}
	slices.SortFunc(result, func(a, b ModelInfo) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return result
}

func modelInfo(model catalogModel) ModelInfo {
	name := model.Name
	if name == "" {
		name = model.ID
	}
	images := model.Attachment || slices.Contains(model.Modalities.Input, "image")
	return ModelInfo{
		ID:          model.ID,
		Name:        name,
		Description: model.Description,
		Capabilities: Capabilities{
			Tools:           model.ToolCall,
			Images:          images,
			Thinking:        model.Reasoning,
			ContextWindow:   model.Limit.Context,
			MaxOutputTokens: model.Limit.Output,
			ThinkingLevels:  thinkingLevels(model.ReasoningOptions),
		},
	}
}
