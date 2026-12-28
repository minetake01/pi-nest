package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DecisionQuestion asks a decision model to pick one of the choices. Input is
// the evidence it judges.
type DecisionQuestion struct {
	Input        string
	Instructions string
	Choices      []DecisionChoice
}

type DecisionChoice struct{ Value, Description string }

type DecisionAnswer struct {
	Choice     string
	Confidence *float64
	// Usage is nil when the model did not say.
	Usage *Usage
}

// decisionUsage is what an answer may say it took, in either of the usual names.
type decisionUsage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

func (u *decisionUsage) read() *Usage {
	if u == nil {
		return nil
	}
	usage := Usage{InputTokens: max(u.InputTokens, u.PromptTokens), OutputTokens: max(u.OutputTokens, u.CompletionTokens)}
	usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	if usage.TotalTokens == 0 {
		return nil
	}
	return &usage
}

// refusedDecision is an answer of the endpoint that is no decision.
type refusedDecision struct {
	status  int
	message string
}

func (e *refusedDecision) Error() string {
	return fmt.Sprintf("decision request failed (%d): %.400s", e.status, e.message)
}

func (e *refusedDecision) Code() int { return e.status }

type DecisionModel struct {
	Reference Reference
	Name      string
}

// DecisionClient calls a /decisions endpoint using the same provider
// credentials and backend routing as chat completions. Only providers that
// expose the decisions interface resolve to a client.
type DecisionClient struct {
	BaseURL string
	APIKey  string
	Model   string
	HTTP    *http.Client
	Headers map[string]string
	// SystemOne says that the endpoint speaks TypeSafe's format, not OpenAI's.
	SystemOne bool
}

func (f *Factory) DecisionClient(reference Reference) (*DecisionClient, error) {
	if err := reference.Validate(); err != nil {
		return nil, err
	}
	settings, sidecar := f.current()
	if reference.Backend == BackendSidecar {
		if sidecar == nil || strings.TrimSpace(sidecar.BaseURL) == "" {
			return nil, fmt.Errorf("model %s requires a subscription sidecar, but no sidecar is configured", reference)
		}
		return &DecisionClient{
			BaseURL: strings.TrimRight(sidecar.BaseURL, "/"),
			APIKey:  sidecar.APIKey,
			Model:   reference.Model,
			HTTP:    firstHTTPClient(sidecar.HTTPClient, f.client),
			Headers: sidecar.Headers,
		}, nil
	}
	if provider, ok := reference.provider(); !ok || provider.decisions == nil {
		return nil, fmt.Errorf("provider %q does not expose the decisions interface", reference.Provider)
	}
	provider, credential, err := connection(settings, reference.Provider)
	if err != nil {
		return nil, err
	}
	return &DecisionClient{
		BaseURL:   strings.TrimRight(credential.BaseURL, "/"),
		APIKey:    credential.APIKey,
		Model:     reference.Model,
		HTTP:      f.client,
		Headers:   credential.Headers,
		SystemOne: provider.decisions.systemOne,
	}, nil
}

// DecisionModels asks the configured providers for their decision models, which
// models.dev does not list. An error comes with the models of the providers that
// did answer.
func (f *Factory) DecisionModels(ctx context.Context) ([]DecisionModel, error) {
	settings, _ := f.current()
	result, problems := []DecisionModel{}, []error{}
	for _, provider := range Providers {
		source := provider.decisions
		if source == nil || settings == nil || !settings.Providers[provider.ID].Configured(provider.ID) {
			continue
		}
		if known := source.documented; known.id != "" {
			result = append(result, DecisionModel{Reference{BackendDirect, provider.ID, known.id}, known.name})
		}
		if source.list == "" {
			continue
		}
		client, err := f.DecisionClient(Reference{BackendDirect, provider.ID, "list"})
		if err != nil {
			problems = append(problems, err)
			continue
		}
		var listed struct {
			Data []struct{ ID, Name, Type string }
		}
		if err := client.call(ctx, http.MethodGet, source.list, nil, &listed); err != nil {
			problems = append(problems, fmt.Errorf("list the decision models of %s: %w", provider.ID, err))
			continue
		}
		for _, item := range listed.Data {
			if source.only != "" && item.Type != source.only {
				continue
			}
			if item.Name == "" {
				item.Name = item.ID
			}
			result = append(result, DecisionModel{Reference{BackendDirect, provider.ID, item.ID}, item.Name})
		}
	}
	return result, errors.Join(problems...)
}

const decisionName = "decision"

// Choose returns one of the offered choices or an error.
func (c *DecisionClient) Choose(ctx context.Context, question DecisionQuestion) (DecisionAnswer, error) {
	type answer struct {
		Name       string   `json:"name"`
		Type       string   `json:"type"`
		Choice     string   `json:"choice"`
		Confidence *float64 `json:"confidence"`
	}
	var given answer
	var usage *decisionUsage
	if c.SystemOne {
		criteria := map[string]string{}
		for _, choice := range question.Choices {
			criteria[choice.Value] = choice.Description
		}
		var response struct {
			Answers map[string]answer `json:"answers"`
			Usage   *decisionUsage    `json:"usage"`
		}
		if err := c.call(ctx, http.MethodPost, "/decisions", map[string]any{
			"model": c.Model, "state": question.Input,
			"questions": map[string]any{decisionName: map[string]any{
				"type": "choice", "instructions": question.Instructions, "criteria": criteria,
			}},
		}, &response); err != nil {
			return DecisionAnswer{}, err
		}
		given, usage = response.Answers[decisionName], response.Usage
	} else {
		choices := make([]map[string]string, 0, len(question.Choices))
		for _, choice := range question.Choices {
			choices = append(choices, map[string]string{"value": choice.Value, "description": choice.Description})
		}
		var response struct {
			Answers []answer       `json:"answers"`
			Usage   *decisionUsage `json:"usage"`
		}
		if err := c.call(ctx, http.MethodPost, "/decisions", map[string]any{
			"model": c.Model, "input": question.Input,
			"questions": []any{map[string]any{
				"type": "choice", "name": decisionName, "instructions": question.Instructions, "choices": choices,
			}},
		}, &response); err != nil {
			return DecisionAnswer{}, err
		}
		usage = response.Usage
		for _, item := range response.Answers {
			if item.Name == decisionName {
				given = item
			}
		}
	}
	if given.Type != "choice" {
		return DecisionAnswer{}, fmt.Errorf("decision model %s did not answer the question", c.Model)
	}
	for _, choice := range question.Choices {
		if choice.Value == given.Choice {
			return DecisionAnswer{Choice: given.Choice, Confidence: given.Confidence, Usage: usage.read()}, nil
		}
	}
	return DecisionAnswer{}, fmt.Errorf("decision model %s chose unknown option %q", c.Model, given.Choice)
}

func (c *DecisionClient) call(ctx context.Context, method, path string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	for key, value := range c.Headers {
		request.Header.Set(key, value)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("decision request failed: %w", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &refusedDecision{response.StatusCode, string(payload)}
	}
	if err := json.Unmarshal(payload, result); err != nil {
		return fmt.Errorf("decision endpoint returned an unexpected answer: %w", err)
	}
	return nil
}
