package hubclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type APIError struct {
	Status    int
	Code      string
	Message   string
	Retryable bool
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("Hub request failed (%d %s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("Hub request failed (%d): %s", e.Status, e.Message)
}

type Project struct {
	ProjectID string   `json:"project_id"`
	Name      string   `json:"name"`
	Aliases   []string `json:"aliases"`
	CreatedAt string   `json:"created_at"`
}

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

func NewClient(baseURL, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    httpClient,
	}
}

func (c *Client) AppendEvent(ctx context.Context, event CanonicalEvent) error {
	response, err := c.send(ctx, http.MethodPost, "/api/events", event, "")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusConflict {
		apiErr := readAPIError(response)
		if apiErr.Code == "duplicate_event" {
			return nil
		}
		return apiErr
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return readAPIError(response)
	}
	return nil
}

func (c *Client) PutBlob(ctx context.Context, key string, data []byte, contentType string) (BlobDigest, error) {
	response, err := c.send(ctx, http.MethodPut, "/api/blobs/"+url.PathEscape(key), data, contentType)
	if err != nil {
		return BlobDigest{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return BlobDigest{}, readAPIError(response)
	}
	sum := sha256.Sum256(data)
	return BlobDigest{
		Key:         key,
		SHA256:      hex.EncodeToString(sum[:]),
		Size:        len(data),
		ContentType: contentType,
	}, nil
}

// PutSnapshot uploads a content-addressed context snapshot. The Hub creates a
// digest only once and accepts a repeated upload of the same bytes.
func (c *Client) PutSnapshot(ctx context.Context, digest string, data []byte) error {
	response, err := c.send(ctx, http.MethodPut, "/api/snapshots/"+url.PathEscape(digest), data, "application/json")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return readAPIError(response)
	}
	return nil
}

func (c *Client) FindProjectByAlias(ctx context.Context, alias string) (*Project, error) {
	response, err := c.send(ctx, http.MethodGet, "/api/projects/resolve?alias="+url.QueryEscape(alias), nil, "")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	var body struct {
		Project *Project `json:"project"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode project: %w", err)
	}
	if body.Project == nil {
		return nil, fmt.Errorf("Hub returned no project")
	}
	return body.Project, nil
}

func (c *Client) CreateProject(ctx context.Context, name string, aliases []string) (*Project, error) {
	input := map[string]any{"name": name}
	if len(aliases) > 0 {
		input["aliases"] = aliases
	}
	response, err := c.send(ctx, http.MethodPost, "/api/projects", input, "application/json")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	var body struct {
		Project *Project `json:"project"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode project: %w", err)
	}
	if body.Project == nil {
		return nil, fmt.Errorf("Hub returned no project")
	}
	return body.Project, nil
}

func (c *Client) AddProjectAlias(ctx context.Context, projectID, alias string) (*Project, error) {
	response, err := c.send(ctx, http.MethodPost, "/api/projects/"+url.PathEscape(projectID)+"/aliases", map[string]string{"alias": alias}, "application/json")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	var body struct {
		Project *Project `json:"project"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode project: %w", err)
	}
	if body.Project == nil {
		return nil, fmt.Errorf("Hub returned no project")
	}
	return body.Project, nil
}

func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	response, err := c.send(ctx, http.MethodGet, "/api/projects", nil, "")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	var body struct {
		Projects []Project `json:"projects"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode projects: %w", err)
	}
	return body.Projects, nil
}

// Definitions returns the Hub-owned skill and MCP definitions manifest.
func (c *Client) Definitions(ctx context.Context) ([]byte, error) {
	response, err := c.send(ctx, http.MethodGet, "/api/definitions", nil, "")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("read Hub definitions: %w", err)
	}
	return data, nil
}

// HarnessTool calls one read-only Hub harness tool natively for the node.
func (c *Client) HarnessTool(ctx context.Context, name string, args map[string]any, projectID *string) (json.RawMessage, error) {
	body := map[string]any{"name": name, "args": args}
	if projectID != nil {
		body["project_id"] = *projectID
	}
	response, err := c.send(ctx, http.MethodPost, "/api/harness-tools", body, "application/json")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decode harness tool result: %w", err)
	}
	return envelope.Result, nil
}

func (c *Client) send(ctx context.Context, method, path string, body any, contentType string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		switch value := body.(type) {
		case []byte:
			reader = bytes.NewReader(value)
		case io.Reader:
			reader = value
		default:
			data, err := json.Marshal(value)
			if err != nil {
				return nil, fmt.Errorf("encode Hub request: %w", err)
			}
			reader = bytes.NewReader(data)
			if contentType == "" {
				contentType = "application/json"
			}
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("build Hub request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, &APIError{Message: err.Error(), Retryable: true}
	}
	return response, nil
}

func readAPIError(response *http.Response) *APIError {
	apiErr := &APIError{
		Status:    response.StatusCode,
		Message:   response.Status,
		Retryable: response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500,
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope); err == nil {
		apiErr.Code = envelope.Error.Code
		if envelope.Error.Message != "" {
			apiErr.Message = envelope.Error.Message
		}
	}
	return apiErr
}
