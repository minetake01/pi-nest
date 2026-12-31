package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// DecisionQuestion asks a decision model to pick one of the choices. Input is
// the evidence it judges, and Images belong to it. Only a model that decides on
// images takes them.
type DecisionQuestion struct {
	Input        string
	Images       []Image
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
	// Images says that it also looks at images.
	Images bool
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
			return nil, fmt.Errorf("モデル %s を使うには、CLIProxyAPI の起動が必要です", reference)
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
		return nil, fmt.Errorf("%s のモデルは、判断モデルとして使えません", reference.Connection())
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
		if provider.decisions == nil || settings == nil || !settings.Providers[provider.ID].Configured(provider.ID) {
			continue
		}
		models, err := f.decisionModelsOf(ctx, provider)
		result = append(result, models...)
		if err != nil {
			problems = append(problems, err)
		}
	}
	return result, errors.Join(problems...)
}

func (f *Factory) decisionModelsOf(ctx context.Context, provider Provider) ([]DecisionModel, error) {
	source, result := provider.decisions, []DecisionModel{}
	if known := source.documented; known.id != "" {
		result = append(result, DecisionModel{Reference: Reference{BackendDirect, provider.ID, known.id}, Name: known.name})
	}
	if source.list == "" {
		return result, nil
	}
	client, err := f.DecisionClient(Reference{BackendDirect, provider.ID, "list"})
	if err != nil {
		return result, err
	}
	var listed struct {
		Data []struct {
			ID, Name, Type string
			Modalities     struct{ Input []string }
		}
	}
	if err := client.call(ctx, http.MethodGet, source.list, nil, &listed); err != nil {
		return result, fmt.Errorf("%s の判断モデルの一覧を取得できません: %w", provider.Name, err)
	}
	for _, item := range listed.Data {
		if source.only != "" && item.Type != source.only {
			continue
		}
		if item.Name == "" {
			item.Name = item.ID
		}
		result = append(result, DecisionModel{
			Reference: Reference{BackendDirect, provider.ID, item.ID}, Name: item.Name,
			Images: !source.systemOne && slices.Contains(item.Modalities.Input, "image/png"),
		})
	}
	return result, nil
}

// DecidesOnImages asks the provider whether the decision model looks at images.
// One that no list describes counts as one that does not.
func (f *Factory) DecidesOnImages(ctx context.Context, reference Reference) (bool, error) {
	provider, ok := reference.provider()
	if !ok || provider.decisions == nil {
		return false, nil
	}
	models, err := f.decisionModelsOf(ctx, provider)
	return slices.ContainsFunc(models, func(item DecisionModel) bool { return item.Reference == reference && item.Images }), err
}

const decisionName = "decision"

// evidence is what OpenAI's format takes as the input: a text, or a message when
// images belong to it.
func (q DecisionQuestion) evidence() any {
	if len(q.Images) == 0 {
		return q.Input
	}
	parts := []any{map[string]any{"type": "input_text", "text": q.Input}}
	for _, image := range q.Images {
		parts = append(parts, map[string]any{
			"type": "input_image", "image_url": "data:" + image.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(image.Data),
		})
	}
	return []any{map[string]any{"role": "user", "content": parts}}
}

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
		if len(question.Images) > 0 {
			return DecisionAnswer{}, fmt.Errorf("decision model %s takes no images", c.Model)
		}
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
			"model": c.Model, "input": question.evidence(),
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
