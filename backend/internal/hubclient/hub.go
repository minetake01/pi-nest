// Package hubclient is what the devices ask of the Hub, and the steps by which a
// new device is registered.
package hubclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"

	"github.com/minetake01/pod-harness/backend/internal/conn"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// Client is a connection whose other end is the Hub.
type Client struct{ *conn.Client }

// Dial prepares a client for the Hub with that key; any other is refused.
func Dial(key *trust.Key, address, hub string) (*Client, error) {
	client, err := conn.Dial(key, address, hub)
	return &Client{client}, err
}

type logAnswer struct {
	Log []trust.Signed `json:"log"`
}

// Devices reads the device log as the Hub shows it.
func (c *Client) Devices(ctx context.Context) ([]trust.Signed, error) {
	var answer logAnswer
	err := c.JSON(ctx, http.MethodGet, "/api/devices", nil, &answer)
	return answer.Log, err
}

// AddEntry hands in one signed change and returns the log after it.
func (c *Client) AddEntry(ctx context.Context, entry trust.Signed) ([]trust.Signed, error) {
	var answer logAnswer
	err := c.JSON(ctx, http.MethodPost, "/api/devices", map[string]any{"entry": entry}, &answer)
	return answer.Log, err
}

const archives = "/api/definitions/archives/"

// PutDefinitionArchive uploads the files of a definition by their digest.
func (c *Client) PutDefinitionArchive(ctx context.Context, digest string, data []byte) error {
	_, err := c.Bytes(ctx, http.MethodPut, archives+url.PathEscape(digest), data, "application/zip")
	return err
}

func (c *Client) DefinitionArchive(ctx context.Context, digest string) ([]byte, error) {
	return c.Addressed(ctx, archives, digest)
}

// Tunnel asks for a connection to the node with that key.
func (c *Client) Tunnel(ctx context.Context, node string) (net.Conn, error) {
	return c.Upgrade(ctx, "/api/tunnels?node="+url.QueryEscape(node))
}

// Attach is how a node takes the other end of a tunnel the Hub told it of.
func (c *Client) Attach(ctx context.Context, id string) (net.Conn, error) {
	return c.Upgrade(ctx, "/api/tunnels/"+url.PathEscape(id))
}

// AppendEvent also succeeds for an event the Hub already has: the answer to an
// earlier try was lost.
func (c *Client) AppendEvent(ctx context.Context, event domain.Event) error {
	err := c.JSON(ctx, http.MethodPost, "/api/events", event, nil)
	var refused *conn.Error
	if errors.As(err, &refused) && refused.Code == "duplicate_event" {
		return nil
	}
	return err
}

// PutSnapshot uploads a content-addressed part of a session's history. The Hub
// creates a digest only once and accepts a repeated upload of the same bytes.
func (c *Client) PutSnapshot(ctx context.Context, digest string, data []byte) error {
	_, err := c.Bytes(ctx, http.MethodPut, "/api/snapshots/"+url.PathEscape(digest), data, "application/octet-stream")
	return err
}

// FindProjectByAlias returns nil when no project has that address.
func (c *Client) FindProjectByAlias(ctx context.Context, alias string) (*domain.Project, error) {
	var body struct {
		Project *domain.Project `json:"project"`
	}
	err := c.JSON(ctx, http.MethodGet, "/api/projects/resolve?alias="+url.QueryEscape(alias), nil, &body)
	var refused *conn.Error
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return nil, nil
	}
	return body.Project, err
}

func (c *Client) ListProjects(ctx context.Context) ([]domain.Project, error) {
	var body struct {
		Projects []domain.Project `json:"projects"`
	}
	err := c.JSON(ctx, http.MethodGet, "/api/projects", nil, &body)
	return body.Projects, err
}

// EnsureProject gives the Hub a project this node made.
func (c *Client) EnsureProject(ctx context.Context, project domain.Project) error {
	return c.JSON(ctx, http.MethodPost, "/api/projects", project, nil)
}

func (c *Client) Session(ctx context.Context, id string) (domain.Session, error) {
	var body struct{ Session domain.Session }
	err := c.JSON(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(id), nil, &body)
	return body.Session, err
}

// Sessions lists the latest sessions. An untitled one has its first message as
// the title here.
func (c *Client) Sessions(ctx context.Context) ([]domain.SessionSummary, error) {
	var body struct{ Sessions []domain.SessionSummary }
	err := c.JSON(ctx, http.MethodGet, "/api/sessions?limit=1000", nil, &body)
	return body.Sessions, err
}

func (c *Client) PutSession(ctx context.Context, session domain.Session) error {
	return c.JSON(ctx, http.MethodPut, "/api/sessions/"+url.PathEscape(session.SessionID), session, nil)
}

// Events reads a whole session.
func (c *Client) Events(ctx context.Context, sessionID string) ([]domain.Event, error) {
	const page = 1000
	events := []domain.Event{}
	query := url.Values{"session_id": {sessionID}, "limit": {fmt.Sprint(page)}}
	for {
		var body struct{ Events []domain.Event }
		if err := c.JSON(ctx, http.MethodGet, "/api/events?"+query.Encode(), nil, &body); err != nil {
			return nil, err
		}
		events = append(events, body.Events...)
		if len(body.Events) < page {
			return events, nil
		}
		query.Set("after_event_id", events[len(events)-1].EventID)
	}
}

// Protocol is zero for a Hub from before it told.
func (c *Client) Protocol(ctx context.Context) (int, error) {
	var body struct {
		Protocol int `json:"protocol_version"`
	}
	err := c.JSON(ctx, http.MethodGet, "/api/hub", nil, &body)
	return body.Protocol, err
}

// HarnessTool calls one of the read-only tools for memory and sessions.
func (c *Client) HarnessTool(ctx context.Context, name string, args map[string]any, projectID *string) (json.RawMessage, error) {
	body := map[string]any{"name": name, "args": args}
	if projectID != nil {
		body["project_id"] = *projectID
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	err := c.JSON(ctx, http.MethodPost, "/api/harness-tools", body, &envelope)
	return envelope.Result, err
}

// FoundMemory is a memory that a search returned.
type FoundMemory struct {
	ID       string `json:"id"`
	Content  string `json:"content"`
	StatedAt string `json:"stated_at"`
}

// SearchMemory looks for what a session does not know: memories written from its
// own messages are left out.
func (c *Client) SearchMemory(ctx context.Context, sessionID string, projectID *string, query string, limit int) ([]FoundMemory, error) {
	values := url.Values{"q": {query}, "limit": {fmt.Sprint(limit)}, "exclude_session_id": {sessionID}}
	if projectID != nil {
		values.Set("project_id", *projectID)
	}
	var body struct{ Units []FoundMemory }
	err := c.JSON(ctx, http.MethodGet, "/api/memory/search?"+values.Encode(), nil, &body)
	return body.Units, err
}
