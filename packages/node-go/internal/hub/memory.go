package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

type EventEnvelope struct {
	EventID   string          `json:"event_id"`
	SessionID string          `json:"session_id"`
	Ts        string          `json:"ts"`
	Actor     string          `json:"actor"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	Seq       int64           `json:"seq"`
	Meta      struct {
		ProjectID *string `json:"project_id"`
	} `json:"meta"`
}

type Cursor struct {
	Name                 string `json:"name"`
	LastProcessedEventID string `json:"last_processed_event_id"`
	Seq                  int64  `json:"seq"`
}

func (c *Client) ReadEvents(ctx context.Context, afterSeq int64, kinds []string, limit int) ([]EventEnvelope, error) {
	query := url.Values{}
	query.Set("after_seq", strconv.FormatInt(afterSeq, 10))
	query.Set("limit", strconv.Itoa(limit))
	for _, kind := range kinds {
		query.Add("kind", kind)
	}
	response, err := c.send(ctx, http.MethodGet, "/api/events?"+query.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readAPIError(response)
	}
	var body struct {
		Events []EventEnvelope `json:"events"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode Hub events: %w", err)
	}
	return body.Events, nil
}

func (c *Client) GetCursor(ctx context.Context, name string) (*Cursor, error) {
	response, err := c.send(ctx, http.MethodGet, "/api/cursors/"+url.PathEscape(name), nil, "")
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
		Cursor *Cursor `json:"cursor"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode Hub cursor: %w", err)
	}
	return body.Cursor, nil
}

func (c *Client) SetCursor(ctx context.Context, name, lastProcessedEventID string, expectedEventID *string) error {
	body := map[string]any{
		"last_processed_event_id": lastProcessedEventID,
		"expected_event_id":       expectedEventID,
	}
	response, err := c.send(ctx, http.MethodPut, "/api/cursors/"+url.PathEscape(name), body, "application/json")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return readAPIError(response)
	}
	return nil
}

func (c *Client) AppendMemoryRun(ctx context.Context, payload any) error {
	response, err := c.send(ctx, http.MethodPost, "/api/memory-runs", payload, "application/json")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return readAPIError(response)
	}
	return nil
}

func (c *Client) HubIdle(ctx context.Context) (bool, error) {
	response, err := c.send(ctx, http.MethodGet, "/api/hub", nil, "")
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false, readAPIError(response)
	}
	var body struct {
		Idle *bool `json:"idle"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&body); err != nil {
		return false, fmt.Errorf("decode Hub idle state: %w", err)
	}
	if body.Idle == nil {
		return false, fmt.Errorf("Hub response has no idle state")
	}
	return *body.Idle, nil
}

func (c *Client) MemoryRunnerTool(ctx context.Context, runID, name string, args map[string]any) (json.RawMessage, error) {
	body := map[string]any{"run_id": runID, "name": name, "args": args}
	response, err := c.send(ctx, http.MethodPost, "/api/memory-runner-tools", body, "application/json")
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
		return nil, fmt.Errorf("decode Memory Runner tool result: %w", err)
	}
	return envelope.Result, nil
}

func (e EventEnvelope) Text() string {
	var payload struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return ""
	}
	return payload.Text
}
