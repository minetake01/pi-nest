package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"
)

type Model struct {
	ID      string `json:"id"`
	OwnedBy string `json:"owned_by"`
}

// ListModels asks the running sidecar which subscription models it exposes.
func (p *Process) ListModels(ctx context.Context) ([]Model, error) {
	var body struct {
		Data []Model `json:"data"`
	}
	err := p.listModels(ctx, "", &body)
	return body.Data, err
}

// ListDecisionModels returns those that answer decision questions. The sidecar
// says so only in the list it makes for the client pi, which lacks the owners.
func (p *Process) ListDecisionModels(ctx context.Context) ([]Model, error) {
	var body struct {
		Models []struct {
			Slug              string `json:"slug"`
			SupportsDecisions bool   `json:"supports_decisions"`
		} `json:"models"`
	}
	if err := p.listModels(ctx, "?client_version=pi", &body); err != nil {
		return nil, err
	}
	deciding := map[string]bool{}
	for _, item := range body.Models {
		if item.SupportsDecisions {
			deciding[item.Slug] = true
		}
	}
	if len(deciding) == 0 {
		return nil, nil
	}
	models, err := p.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(models, func(item Model) bool { return !deciding[item.ID] }), nil
}

func (p *Process) listModels(ctx context.Context, query string, body any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.BaseURL+"/v1/models"+query, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+p.APIKey)
	response, err := (&http.Client{Timeout: 15 * time.Second}).Do(request)
	if err != nil {
		return fmt.Errorf("CLIProxyAPI のモデルの一覧を取得できません: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("CLIProxyAPI のモデルの一覧を取得できません: HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(body); err != nil {
		return fmt.Errorf("CLIProxyAPI のモデルの一覧を読めません: %w", err)
	}
	return nil
}
