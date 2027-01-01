package hub

import (
	"net/http"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/record"
	"github.com/minetake01/pod-harness/backend/internal/serve"
	"github.com/minetake01/pod-harness/backend/internal/version"
)

const (
	maxBodyBytes     = 10 << 20
	maxSnapshotBytes = 64 << 20
)

// Handler serves Pod Harness's own devices, which TLS client keys identify.
func (h *Hub) Handler() http.Handler {
	mux := h.mux(serve.Registered(h.Devices))
	mux.HandleFunc("/ws", h.sockets.Upgrade)
	h.enrollment(mux)
	return mux
}

// ToolsHandler serves external programs, which bring an access token.
func (h *Hub) ToolsHandler() http.Handler { return h.mux(h.tokens.authenticate) }

func (h *Hub) mux(authenticate serve.Authenticator) *http.ServeMux {
	mux := serve.Mux(h.record.Routes().With(h.routes()), authenticate, h.log)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	return mux
}

// routes are those that only the Hub has.
func (h *Hub) routes() serve.Routes {
	return serve.Routes{
		"/api/hub":                           {"GET": {Roles: serve.Anyone, Handle: h.getHub}},
		"/mcp":                               {"POST": {Roles: serve.Anyone, Handle: h.postMCP}},
		"/api/devices":                       {"GET": {Roles: serve.Devices, Handle: h.getDevices}, "POST": {Roles: serve.GUIOnly, Handle: h.postDevice}},
		"/api/harness-tools":                 {"POST": {Roles: serve.Anyone, Handle: h.postHarnessTool}},
		"/api/definitions":                   {"GET": {Roles: serve.Devices, Handle: h.getDefinitions}, "PUT": {Roles: serve.GUIOnly, Handle: h.putDefinitions}},
		"/api/definitions/archives/{digest}": {"GET": {Roles: serve.Devices, Handle: h.getDefinitionArchive}, "PUT": {Roles: serve.GUIOnly, Handle: h.putDefinitionArchive}},
		"/api/events":                        {"POST": {Roles: serve.NodeOnly, Handle: h.postEvent}},
		"/api/sessions/{id}":                 {"GET": {Roles: serve.Devices, Handle: h.getSession}, "PUT": {Roles: serve.NodeOnly, Handle: h.putSession}},
		"/api/tunnels":                       {"GET": {Roles: serve.GUIOnly, Handle: h.getTunnel}},
		"/api/tunnels/{id}":                  {"GET": {Roles: serve.NodeOnly, Handle: h.attachTunnel}},
		"/api/projects":                      {"POST": {Roles: serve.NodeOnly, Handle: h.postProject}},
		"/api/projects/resolve":              {"GET": {Roles: serve.Anyone, Handle: h.resolveProject}},
		"/api/memory":                        {"GET": {Roles: serve.Anyone, Handle: h.getMemory}},
		"/api/memory/search":                 {"GET": {Roles: serve.NodeOnly, Handle: h.searchMemory}},
		"/api/memory/sessions/{id}":          {"GET": {Roles: serve.Anyone, Handle: h.getSessionMemory}},
		"/api/memory-runs":                   {"GET": {Roles: serve.Anyone, Handle: h.getMemoryRuns}},
		"/api/memory-runs/{id}/changes":      {"GET": {Roles: serve.Anyone, Handle: h.getMemoryChanges}},
		"/api/snapshots/{digest}":            {"PUT": {Roles: serve.NodeOnly, Handle: h.putSnapshot}},
	}
}

func (h *Hub) getHub(c *serve.Call) error {
	return c.Send(200, struct {
		version.About
		StartedAt string `json:"started_at"`
		Idle      bool   `json:"idle"`
	}{version.Hello(), h.startedAt, h.Activity.Idle()})
}

func (h *Hub) postMCP(c *serve.Call) error {
	project, err := c.Text("project_id")
	if err != nil {
		return err
	}
	body, err := c.Value(maxBodyBytes)
	if err != nil {
		return err
	}
	status, payload := h.mcp(c.Context(), body, project)
	if payload == nil {
		c.W.WriteHeader(status)
		return nil
	}
	return c.Send(status, payload)
}

func (h *Hub) postHarnessTool(c *serve.Call) error {
	body, err := c.Value(maxBodyBytes)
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
	return c.Send(200, map[string]any{"result": result})
}

func (h *Hub) postEvent(c *serve.Call) error {
	body, err := c.Value(maxBodyBytes)
	if err != nil {
		return err
	}
	event, err := domain.ParseEvent(body)
	if err != nil {
		return err
	}
	if err := h.record.Append(c.Context(), event, c.Who.NodeID); err != nil {
		return err
	}
	if event.Kind == "permission" {
		// The node records every decision, also one that no person made.
		if id, _ := event.Payload["request_id"].(string); h.Activity.decided(event.SessionID, id) {
			h.record.SessionsChanged()
		}
	}
	return c.Send(201, map[string]any{"event_id": event.EventID})
}

func (h *Hub) postProject(c *serve.Call) error {
	body, err := c.Value(maxBodyBytes)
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
	h.projectsChanged()
	return c.Send(201, map[string]any{"project": project})
}

func (h *Hub) resolveProject(c *serve.Call) error {
	alias := c.Query("alias")
	if strings.TrimSpace(alias) == "" {
		return serve.BadQuery("alias is required")
	}
	project, err := h.DB.ProjectByAlias(c.Context(), alias)
	if err != nil {
		return err
	}
	if project == nil {
		return domain.HTTPError(404, "project_not_found", "No project matches that alias")
	}
	return c.Send(200, map[string]any{"project": project})
}

func (h *Hub) putSnapshot(c *serve.Call) error {
	name, err := record.Digest(c)
	if err != nil {
		return err
	}
	data, err := c.Bytes(maxSnapshotBytes)
	if err != nil {
		return err
	}
	existed, err := h.snapshots.Put(c.Context(), name, data)
	if err != nil {
		return err
	}
	return sendPut(c, name, existed)
}

// sendPut answers for an object that is written once.
func sendPut(c *serve.Call, name string, existed bool) error {
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}
	return c.Send(status, map[string]any{"digest": name, "existed": existed})
}
