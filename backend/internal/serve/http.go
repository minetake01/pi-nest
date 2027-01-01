// Package serve answers other devices and external tools: who may ask, the HTTP
// routes, and the sockets. What there is to ask, the Hub and the nodes decide.
package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// Logger takes what a caller is not told.
type Logger func(format string, args ...any)

// RoleTool is an external program with an access token. It only reads.
const RoleTool = "tool"

var (
	Anyone  = []string{trust.RoleGUI, trust.RoleNode, RoleTool}
	Devices = []string{trust.RoleGUI, trust.RoleNode}
	GUIOnly = []string{trust.RoleGUI}
	// NodeOnly also covers every record: a GUI has nothing to write, and a tool
	// could put words into the user's mouth.
	NodeOnly = []string{trust.RoleNode}
)

// Principal is who makes a request. Key is empty for a tool, and NodeID for all
// but a node.
type Principal struct{ Role, Key, NodeID string }

func (p Principal) Require(roles []string) error {
	if !slices.Contains(roles, p.Role) {
		return domain.Forbidden("This is not available to a " + p.Role)
	}
	return nil
}

type Authenticator func(*http.Request) (Principal, error)

// Registered recognizes a device by the key its connection proved.
func Registered(devices *trust.Store) Authenticator {
	return func(r *http.Request) (Principal, error) {
		key, ok := trust.PeerKey(r.TLS)
		if !ok {
			return Principal{}, domain.Unauthorized("A Pod Harness device has to identify itself")
		}
		registry := devices.Registry()
		if registry == nil {
			return Principal{}, domain.Unauthorized("この Hub はまだセットアップされていません")
		}
		member, ok := registry.Active(key)
		if !ok {
			return Principal{}, domain.Unauthorized("この機器は登録されていません")
		}
		who := Principal{Role: member.Role, Key: key}
		if member.Role == trust.RoleNode {
			who.NodeID = member.Name
		}
		return who, nil
	}
}

// Only lets in some of those that authenticate accepts.
func Only(roles []string, authenticate Authenticator) Authenticator {
	return func(r *http.Request) (Principal, error) {
		who, err := authenticate(r)
		if err == nil {
			err = who.Require(roles)
		}
		return who, err
	}
}

// Call is one request.
type Call struct {
	*http.Request
	W     http.ResponseWriter
	Who   Principal
	query url.Values
}

// Endpoint is what one method of a path does, and for whom.
type Endpoint struct {
	Roles  []string
	Handle func(*Call) error
}

// Routes are the endpoints by path and method.
type Routes map[string]map[string]Endpoint

// With returns the routes together with others, which may add methods to a path.
func (r Routes) With(others Routes) Routes {
	all := Routes{}
	for _, routes := range []Routes{r, others} {
		for path, methods := range routes {
			if all[path] == nil {
				all[path] = map[string]Endpoint{}
			}
			for method, endpoint := range methods {
				all[path][method] = endpoint
			}
		}
	}
	return all
}

// Mux serves the routes. Whoever is not recognized learns nothing about them.
func Mux(routes Routes, authenticate Authenticator, log Logger) *http.ServeMux {
	mux := http.NewServeMux()
	serve := func(methods map[string]Endpoint) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			who, err := authenticate(r)
			if err == nil && methods == nil {
				err = domain.HTTPError(404, "not_found", "Route not found")
			}
			if err != nil {
				sendError(w, err, who.Role, log)
				return
			}
			endpoint, ok := methods[r.Method]
			if !ok {
				methodNotAllowed(w, methods)
				return
			}
			if err = who.Require(endpoint.Roles); err == nil {
				err = endpoint.Handle(&Call{Request: r, W: w, Who: who, query: r.URL.Query()})
			}
			if err != nil {
				sendError(w, err, who.Role, log)
			}
		}
	}
	for path, methods := range routes {
		mux.HandleFunc(path, serve(methods))
	}
	mux.HandleFunc("/", serve(nil))
	return mux
}

// Unregistered serves devices that have proved their key and nothing else.
func Unregistered(handle func(c *Call, key string) error, log Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := trust.PeerKey(r.TLS)
		err := error(domain.Unauthorized("A Pod Harness device has to identify itself"))
		if ok {
			err = handle(&Call{Request: r, W: w, query: r.URL.Query()}, key)
		}
		if err != nil {
			sendError(w, err, "", log)
		}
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

func methodNotAllowed(w http.ResponseWriter, methods map[string]Endpoint) {
	allowed := make([]string, 0, len(methods))
	for method := range methods {
		allowed = append(allowed, method)
	}
	sort.Strings(allowed)
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	sendJSON(w, 405, map[string]any{"error": map[string]any{"code": "method_not_allowed", "message": "Method not allowed"}})
}

// Failure is what one with that role is told of an error. Devices belong to the
// person who has to fix what is wrong, so they get the reason, however they asked. A
// program with a token, or a stranger, learns only that something is.
func Failure(err error, role string, log Logger) *domain.Error {
	var failure *domain.Error
	if errors.As(err, &failure) {
		return failure
	}
	log("%v", err)
	message := "Internal server error"
	if slices.Contains(Devices, role) {
		message = err.Error()
	}
	return &domain.Error{Code: "internal_error", RPC: domain.RPCHubError, HTTP: http.StatusInternalServerError, Message: message}
}

func sendError(w http.ResponseWriter, err error, role string, log Logger) {
	failure := Failure(err, role, log)
	if failure.HTTP == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	body := map[string]any{"code": failure.Code, "message": failure.Message}
	if failure.Data != nil {
		body["data"] = failure.Data
	}
	sendJSON(w, failure.HTTP, map[string]any{"error": body})
}

// Send answers with JSON.
func (c *Call) Send(status int, body any) error {
	sendJSON(c.W, status, body)
	return nil
}

// SendBytes answers with an object as it is.
func (c *Call) SendBytes(contentType string, data []byte) error {
	c.W.Header().Set("Content-Type", contentType)
	c.W.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = c.W.Write(data)
	return nil
}

// Bytes reads the body.
func (c *Call) Bytes(limit int64) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(c.W, c.Request.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, domain.HTTPError(413, "payload_too_large", "Request body is too large")
	}
	if err == nil && len(data) == 0 {
		return nil, domain.HTTPError(400, "invalid_request", "Request body is required")
	}
	return data, err
}

func invalidJSON() error {
	return domain.HTTPError(400, "invalid_json", "Request body is not valid JSON")
}

// Value reads a JSON body whose fields the caller checks.
func (c *Call) Value(limit int64) (any, error) {
	data, err := c.Bytes(limit)
	if err != nil {
		return nil, err
	}
	value, err := domain.Decode(data)
	if err != nil {
		return nil, invalidJSON()
	}
	return value, nil
}

// Into reads a JSON body into a struct.
func (c *Call) Into(target any, limit int64) error {
	data, err := c.Bytes(limit)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return invalidJSON()
	}
	return nil
}

func BadQuery(format string, args ...any) error {
	return domain.HTTPError(400, "invalid_request", fmt.Sprintf(format, args...))
}

// Query returns a parameter of the address, or "" without one.
func (c *Call) Query(name string) string { return c.query.Get(name) }

// Text returns nil for a parameter that is not there.
func (c *Call) Text(name string) (*string, error) {
	if !c.query.Has(name) {
		return nil, nil
	}
	value := c.query.Get(name)
	if value == "" {
		return nil, BadQuery("%s must not be empty", name)
	}
	return &value, nil
}

// Limit returns zero when none is given.
func (c *Call) Limit(maximum int) (int, error) {
	if !c.query.Has("limit") {
		return 0, nil
	}
	value, err := strconv.Atoi(c.query.Get("limit"))
	if err != nil || value < 1 || value > maximum {
		return 0, BadQuery("limit must be an integer between 1 and %d", maximum)
	}
	return value, nil
}

func (c *Call) Seq(name string) (*int64, error) {
	if !c.query.Has(name) {
		return nil, nil
	}
	value, err := strconv.ParseInt(c.query.Get(name), 10, 64)
	if err != nil || value < 0 {
		return nil, BadQuery("%s must be a non-negative integer", name)
	}
	return &value, nil
}

// List accepts both a repeated parameter and a comma-separated one.
func (c *Call) List(name string, allowed []string) ([]string, error) {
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
