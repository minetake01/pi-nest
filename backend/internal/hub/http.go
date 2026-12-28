package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/packed"
)

const (
	maxBodyBytes = 10 << 20
	maxBlobBytes = 64 << 20
)

// call is one authenticated request.
type call struct {
	*http.Request
	w     http.ResponseWriter
	who   principal
	query url.Values
}

type endpoint struct {
	roles  []string
	handle func(*call) error
}

type methods map[string]endpoint

type authenticator func(*http.Request) (principal, error)

// Handler serves PiNest's own devices, which TLS client keys identify.
func (h *Hub) Handler() http.Handler {
	mux := h.mux(h.device)
	mux.HandleFunc("/ws", h.relay.upgrade)
	h.enrollment(mux)
	return mux
}

// ToolsHandler serves external programs, which bring an access token.
func (h *Hub) ToolsHandler() http.Handler { return h.mux(h.tokens.authenticate) }

func (h *Hub) mux(authenticate authenticator) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, []string{http.MethodGet})
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	})
	for path, endpoints := range h.routes() {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { h.serve(w, r, authenticate, endpoints) })
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { h.serve(w, r, authenticate, nil) })
	return mux
}

func (h *Hub) routes() map[string]methods {
	return map[string]methods{
		"/api/hub": {"GET": {anyone, func(c *call) error {
			return c.send(200, map[string]any{"version": Version, "protocol_version": protocolVersion, "started_at": h.startedAt, "idle": h.turns.Idle()})
		}}},
		"/mcp":                               {"POST": {anyone, h.postMCP}},
		"/api/devices":                       {"GET": {devices, h.getDevices}, "POST": {guiOnly, h.postDevice}},
		"/api/harness-tools":                 {"POST": {anyone, h.postHarnessTool}},
		"/api/definitions":                   {"GET": {devices, h.getDefinitions}, "PUT": {guiOnly, h.putDefinitions}},
		"/api/definitions/archives/{digest}": {"GET": {devices, h.getDefinitionArchive}, "PUT": {guiOnly, h.putDefinitionArchive}},
		"/api/events":                        {"POST": {nodeOnly, h.postEvent}, "GET": {anyone, h.getEvents}},
		"/api/events/search":                 {"GET": {anyone, h.searchEvents}},
		"/api/events/{id}":                   {"GET": {anyone, h.getEvent}},
		"/api/sessions":                      {"GET": {anyone, h.getSessions}},
		"/api/sessions/{id}":                 {"GET": {devices, h.getSession}, "PUT": {nodeOnly, h.putSession}},
		"/api/sessions/{id}/activity":        {"GET": {anyone, h.getActivity}},
		"/api/tunnels":                       {"GET": {guiOnly, h.getTunnel}},
		"/api/tunnels/{id}":                  {"GET": {nodeOnly, h.attachTunnel}},
		"/api/projects":                      {"GET": {anyone, h.getProjects}, "POST": {nodeOnly, h.postProject}},
		"/api/projects/resolve":              {"GET": {anyone, h.resolveProject}},
		"/api/projects/{id}/aliases":         {"POST": {nodeOnly, h.postAlias}},
		"/api/memory":                        {"GET": {anyone, h.getMemory}},
		"/api/memory-runs":                   {"GET": {anyone, h.getMemoryRuns}},
		"/api/memory-runs/{id}/changes":      {"GET": {anyone, h.getMemoryChanges}},
		"/api/snapshots/{digest}":            {"GET": {anyone, h.getSnapshot}, "PUT": {nodeOnly, h.putSnapshot}},
		"/api/blobs/{key}":                   {"GET": {anyone, h.getBlob}, "HEAD": {anyone, h.getBlob}, "PUT": {nodeOnly, h.putBlob}},
	}
}

func (h *Hub) serve(w http.ResponseWriter, r *http.Request, authenticate authenticator, endpoints methods) {
	who, err := authenticate(r)
	if err == nil {
		if endpoints == nil {
			err = domain.HTTPError(404, "not_found", "Route not found")
		} else if target, ok := endpoints[r.Method]; !ok {
			allowed := make([]string, 0, len(endpoints))
			for method := range endpoints {
				allowed = append(allowed, method)
			}
			sort.Strings(allowed)
			methodNotAllowed(w, allowed)
			return
		} else if err = who.require(target.roles); err == nil {
			err = target.handle(&call{Request: r, w: w, who: who, query: r.URL.Query()})
		}
	}
	if err != nil {
		h.sendError(w, err)
	}
}

func sendJSON(w http.ResponseWriter, status int, body any) {
	data, err := domain.Marshal(body)
	if err != nil {
		status, data = 500, []byte(`{"error":{"code":"internal_error","message":"Internal server error"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (c *call) send(status int, body any) error {
	sendJSON(c.w, status, body)
	return nil
}

func methodNotAllowed(w http.ResponseWriter, allowed []string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	sendJSON(w, 405, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "Method not allowed"}})
}

func (h *Hub) sendError(w http.ResponseWriter, err error) {
	var failure *domain.Error
	if !errors.As(err, &failure) {
		h.log("unhandled HTTP error: %v", err)
		sendJSON(w, 500, map[string]any{"error": map[string]any{"code": "internal_error", "message": "Internal server error"}})
		return
	}
	if failure.HTTP == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	body := map[string]any{"code": failure.Code, "message": failure.Message}
	if failure.Data != nil {
		body["data"] = failure.Data
	}
	sendJSON(w, failure.HTTP, map[string]any{"error": body})
}

func (c *call) body(limit int64) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(c.w, c.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, domain.HTTPError(413, "payload_too_large", "Request body is too large")
	}
	if err == nil && len(data) == 0 {
		return nil, domain.HTTPError(400, "invalid_request", "Request body is required")
	}
	return data, err
}

func (c *call) json() (any, error) {
	data, err := c.body(maxBodyBytes)
	if err != nil {
		return nil, err
	}
	value, err := domain.Decode(data)
	if err != nil {
		return nil, domain.HTTPError(400, "invalid_json", "Request body is not valid JSON")
	}
	return value, nil
}

func badQuery(format string, args ...any) error {
	return domain.HTTPError(400, "invalid_request", fmt.Sprintf(format, args...))
}

func (c *call) text(name string) (*string, error) {
	if !c.query.Has(name) {
		return nil, nil
	}
	value := c.query.Get(name)
	if value == "" {
		return nil, badQuery("%s must not be empty", name)
	}
	return &value, nil
}

func (c *call) limit(maximum int) (int, error) {
	if !c.query.Has("limit") {
		return 0, nil
	}
	value, err := strconv.Atoi(c.query.Get("limit"))
	if err != nil || value < 1 || value > maximum {
		return 0, badQuery("limit must be an integer between 1 and %d", maximum)
	}
	return value, nil
}

func (c *call) seq(name string) (*int64, error) {
	if !c.query.Has(name) {
		return nil, nil
	}
	value, err := strconv.ParseInt(c.query.Get(name), 10, 64)
	if err != nil || value < 0 {
		return nil, badQuery("%s must be a non-negative integer", name)
	}
	return &value, nil
}

// list accepts both a repeated parameter and a comma-separated one.
func (c *call) list(name string, allowed []string) ([]string, error) {
	check := &domain.Check{}
	values := []string{}
	for _, group := range c.query[name] {
		for _, value := range strings.Split(group, ",") {
			if value = strings.TrimSpace(value); value != "" {
				values = append(values, check.Enum(value, name, allowed))
			}
		}
	}
	return values, check.Err
}

func (h *Hub) postMCP(c *call) error {
	project, err := c.text("project_id")
	if err != nil {
		return err
	}
	body, err := c.json()
	if err != nil {
		return err
	}
	status, payload := h.mcp(c.Context(), body, project)
	if payload == nil {
		c.w.WriteHeader(status)
		return nil
	}
	return c.send(status, payload)
}

func (h *Hub) postHarnessTool(c *call) error {
	body, err := c.json()
	if err != nil {
		return err
	}
	check := &domain.Check{}
	record := check.Object(body, "body")
	name := check.String(domain.Field(record, "name"), "body.name")
	args := domain.Object{}
	if value := domain.Field(record, "args"); !domain.IsMissing(value) {
		args = check.Object(value, "body.args")
	}
	if check.Err != nil {
		return check.Err
	}
	var project *string
	if id, ok := record["project_id"].(string); ok && id != "" {
		project = &id
	}
	result, err := h.readTool(c.Context(), project, name, args)
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"result": result})
}

func (h *Hub) postEvent(c *call) error {
	body, err := c.json()
	if err != nil {
		return err
	}
	var epoch *int64
	if raw := c.Header.Get("X-PiNest-Node-Epoch"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			return badQuery("X-PiNest-Node-Epoch must be a non-negative integer")
		}
		epoch = &value
	}
	event, err := h.appendEvent(c.Context(), body, c.who.nodeID, epoch)
	if err != nil {
		return err
	}
	return c.send(201, map[string]any{"event_id": event.EventID})
}

func (h *Hub) getEvents(c *call) error {
	var query hubdb.EventQuery
	var failures [9]error
	query.SessionID, failures[0] = c.text("session_id")
	query.ProjectID, failures[1] = c.text("project_id")
	query.AfterEventID, failures[2] = c.text("after_event_id")
	query.AfterSeq, failures[3] = c.seq("after_seq")
	query.BeforeSeq, failures[4] = c.seq("before_seq")
	query.Kinds, failures[5] = c.list("kind", domain.EventKinds)
	query.Actors, failures[6] = c.list("actor", domain.Actors)
	query.Limit, failures[7] = c.limit(5000)
	query.BeforeEventID, failures[8] = c.text("before_event_id")
	for _, err := range failures {
		if err != nil {
			return err
		}
	}
	if query.SessionID != nil {
		if err := h.ensure(c.Context(), *query.SessionID); err != nil {
			return err
		}
	}
	events, err := h.DB.ReadEvents(c.Context(), query)
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"events": events})
}

func (h *Hub) searchEvents(c *call) error {
	query := hubdb.SearchQuery{Query: c.query.Get("q")}
	if strings.TrimSpace(query.Query) == "" {
		return badQuery("q is required")
	}
	var failures [3]error
	query.SessionID, failures[0] = c.text("session_id")
	query.ProjectID, failures[1] = c.text("project_id")
	query.Limit, failures[2] = c.limit(500)
	for _, err := range failures {
		if err != nil {
			return err
		}
	}
	events, err := h.DB.SearchEvents(c.Context(), query)
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"events": events})
}

func (h *Hub) getEvent(c *call) error {
	event, err := h.DB.Event(c.Context(), c.PathValue("id"))
	if err != nil {
		return err
	}
	if event == nil {
		return domain.HTTPError(404, "event_not_found", "Event does not exist")
	}
	return c.send(200, map[string]any{"event": event})
}

func (h *Hub) getSessions(c *call) error {
	project, err := c.text("project_id")
	if err != nil {
		return err
	}
	query := sessionQuery{project: project, hasProject: project != nil}
	if c.query.Has("status") {
		query.status = c.query.Get("status")
		if !slices.Contains(domain.SessionStatuses, query.status) {
			return badQuery("status must be one of %s", strings.Join(domain.SessionStatuses, ", "))
		}
	}
	if query.limit, err = c.limit(maxSessionLimit); err != nil {
		return err
	}
	sessions, err := h.sessions(c.Context(), query)
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"sessions": sessions})
}

func (h *Hub) getActivity(c *call) error {
	if err := h.ensure(c.Context(), c.PathValue("id")); err != nil {
		return err
	}
	activity, err := h.DB.SessionActivity(c.Context(), c.PathValue("id"))
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"activity": activity})
}

func (h *Hub) getProjects(c *call) error {
	projects, err := h.DB.Projects(c.Context())
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"projects": projects})
}

func (h *Hub) postProject(c *call) error {
	body, err := c.json()
	if err != nil {
		return err
	}
	check := &domain.Check{}
	record := check.Object(body, "project")
	name := check.String(domain.Field(record, "name"), "project.name")
	var aliases []string
	if value := domain.Field(record, "aliases"); !domain.IsMissing(value) {
		aliases = check.Strings(value, "project.aliases")
	}
	// A node that was away from the Hub has already named the project.
	id := check.Optional(domain.Field(record, "project_id"), "project.project_id")
	if check.Err != nil {
		return check.Err
	}
	var project *domain.Project
	if id != nil {
		project, err = h.DB.EnsureProject(c.Context(), domain.Project{ProjectID: *id, Name: name, Aliases: aliases})
	} else {
		project, err = h.DB.CreateProject(c.Context(), name, aliases)
	}
	if err != nil {
		return err
	}
	h.relay.projectsChanged()
	return c.send(201, map[string]any{"project": project})
}

func (h *Hub) resolveProject(c *call) error {
	alias := c.query.Get("alias")
	if strings.TrimSpace(alias) == "" {
		return badQuery("alias is required")
	}
	project, err := h.DB.ProjectByAlias(c.Context(), alias)
	if err != nil {
		return err
	}
	if project == nil {
		return domain.HTTPError(404, "project_not_found", "No project matches that alias")
	}
	return c.send(200, map[string]any{"project": project})
}

func (h *Hub) postAlias(c *call) error {
	body, err := c.json()
	if err != nil {
		return err
	}
	check := &domain.Check{}
	alias := check.String(domain.Field(check.Object(body, "body"), "alias"), "body.alias")
	if check.Err != nil {
		return check.Err
	}
	project, err := h.DB.AddProjectAlias(c.Context(), c.PathValue("id"), alias)
	if err != nil {
		return err
	}
	return c.send(200, map[string]any{"project": project})
}

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (c *call) digest() (digest, key string, err error) {
	digest = c.PathValue("digest")
	if !digestPattern.MatchString(digest) {
		return "", "", domain.HTTPError(404, "not_found", "Route not found")
	}
	return digest, "snapshots/v2/" + digest, nil
}

func matches(data []byte, digest string) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == digest
}

// snapshot reads the stored object, which is compressed, and checks its content.
func (h *Hub) snapshot(ctx context.Context, digest, key string) ([]byte, error) {
	object, err := h.Blobs.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	data, err := packed.Unpack(object.Data)
	if err != nil || !matches(data, digest) {
		return nil, domain.HTTPError(500, "snapshot_corrupt", "Snapshot does not match its digest")
	}
	return data, nil
}

func (h *Hub) getSnapshot(c *call) error {
	digest, key, err := c.digest()
	if err != nil {
		return err
	}
	data, err := h.snapshot(c.Context(), digest, key)
	if err != nil {
		return err
	}
	// It claims nothing about the bytes: a snapshot is the JSON of a part of a
	// model's context or an image, and whatever refers to it says which.
	c.w.Header().Set("Content-Type", "application/octet-stream")
	c.w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = c.w.Write(data)
	return nil
}

// putSnapshot creates a digest once. The blob store itself can replace an
// object, so what is stored is checked before a repeated upload is accepted.
func (h *Hub) putSnapshot(c *call) error {
	digest, key, err := c.digest()
	if err != nil {
		return err
	}
	data, err := c.body(maxBlobBytes)
	if err != nil {
		return err
	}
	if !matches(data, digest) {
		return domain.HTTPError(400, "digest_mismatch", "Snapshot body does not match its digest")
	}
	existing, err := h.Blobs.Head(c.Context(), key)
	if err != nil {
		return err
	}
	if existing != nil {
		if _, err := h.snapshot(c.Context(), digest, key); err != nil {
			return err
		}
		return c.send(200, map[string]any{"digest": digest, "existed": true})
	}
	stored, err := packed.Pack(data)
	if err != nil {
		return err
	}
	if _, err := h.Blobs.Put(c.Context(), key, stored, "application/gzip"); err != nil {
		return err
	}
	return c.send(201, map[string]any{"digest": digest, "existed": false})
}

// blobKey keeps the general blob routes away from what has rules of its own.
func (c *call) blobKey() (string, error) {
	key := c.PathValue("key")
	if strings.HasPrefix(key, "snapshots/") {
		return "", domain.Forbidden("Snapshots are write-once and only available through /api/snapshots")
	}
	if strings.HasPrefix(key, "memory/") || strings.HasPrefix(key, "definitions/") {
		return "", domain.Forbidden("The Hub manages this object itself")
	}
	return key, nil
}

func (h *Hub) getBlob(c *call) error {
	key, err := c.blobKey()
	if err != nil {
		return err
	}
	object, err := h.Blobs.Get(c.Context(), key)
	if err != nil {
		return err
	}
	header := c.w.Header()
	header.Set("Content-Type", "application/octet-stream")
	if object.ContentType != nil {
		header.Set("Content-Type", *object.ContentType)
	}
	if object.ETag != nil {
		header.Set("ETag", *object.ETag)
	}
	header.Set("Content-Length", strconv.Itoa(len(object.Data)))
	header.Set("Cache-Control", "no-store")
	_, _ = c.w.Write(object.Data)
	return nil
}

func (h *Hub) putBlob(c *call) error {
	key, err := c.blobKey()
	if err != nil {
		return err
	}
	data, err := c.body(maxBlobBytes)
	if err != nil {
		return err
	}
	contentType := c.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	metadata, err := h.Blobs.Put(c.Context(), key, data, contentType)
	if err != nil {
		return err
	}
	return c.send(201, map[string]any{"blob": metadata})
}
