package domain

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	RPCParseError     = -32700
	RPCInvalidRequest = -32600
	RPCMethodNotFound = -32601
	RPCInvalidParams  = -32602
	RPCInternalError  = -32603
)

// Implementation-defined server errors live inside JSON-RPC's reserved
// -32000..-32099 window.
const (
	RPCHubError               = -32000
	RPCSessionNotFound        = -32002
	RPCForbidden              = -32003
	RPCWriterLockConflict     = -32010
	RPCNodeOffline            = -32011
	RPCInvalidCursor          = -32012
	RPCNodeConflict           = -32013
	RPCProjectAliasConflict   = -32014
	RPCAlreadySubscribed      = -32017
	RPCDuplicateEvent         = -32018
	RPCProjectPathUnavailable = -32019
)

// Error is a failure a Hub client can act on. It is classified once, by what
// went wrong, and each transport projects it: HTTP as a status and an
// envelope, WebSocket as a JSON-RPC error whose data carries the code as kind.
// Any other error is internal and its text stays in the log.
type Error struct {
	Code    string
	RPC     int
	HTTP    int
	Message string
	Data    map[string]any
}

func (e *Error) Error() string { return e.Message }

func quote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func nullable(value *string) string {
	if value == nil {
		return "null"
	}
	return *value
}

func Invalid(path, detail string) *Error {
	return &Error{Code: "invalid_request", RPC: RPCInvalidParams, HTTP: http.StatusBadRequest,
		Message: path + ": " + detail, Data: map[string]any{"path": path}}
}

// HTTPError states a failure in HTTP terms directly: a bad query parameter, an
// oversized body, a route that does not exist.
func HTTPError(status int, code, message string) *Error {
	return &Error{Code: code, RPC: RPCInvalidRequest, HTTP: status, Message: message}
}

func Unauthorized(message string) *Error {
	return &Error{Code: "unauthorized", RPC: RPCInvalidRequest, HTTP: http.StatusUnauthorized, Message: message}
}

func Forbidden(message string, scopes ...string) *Error {
	failure := &Error{Code: "forbidden", RPC: RPCForbidden, HTTP: http.StatusForbidden, Message: message}
	if len(scopes) > 0 {
		failure.Data = map[string]any{"required_scopes": scopes}
	}
	return failure
}

func MissingScope(scopes []string) *Error {
	return Forbidden("This credential lacks one of the required scopes: "+strings.Join(scopes, ", "), scopes...)
}

func InvalidGitRemote(input, reason string) *Error {
	return &Error{Code: "invalid_git_remote", RPC: RPCInvalidParams, HTTP: http.StatusBadRequest,
		Message: fmt.Sprintf("Invalid git remote URL %s: %s", quote(input), reason)}
}

func DuplicateEvent(id string) *Error {
	return &Error{Code: "duplicate_event", RPC: RPCDuplicateEvent, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Event %s already exists; the canonical log is append-only", id),
		Data:    map[string]any{"event_id": id}}
}

func InvalidCursor(sessionID, eventID, reason string) *Error {
	return &Error{Code: "invalid_cursor", RPC: RPCInvalidCursor, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Cannot resume session %s after event %s: %s", sessionID, eventID, reason),
		Data:    map[string]any{"session_id": sessionID, "event_id": eventID}}
}

func ProjectNotFound(id string) *Error {
	return &Error{Code: "project_not_found", RPC: RPCInvalidParams, HTTP: http.StatusNotFound,
		Message: fmt.Sprintf("Project %s does not exist", id), Data: map[string]any{"project_id": id}}
}

func ProjectAliasConflict(alias, owner string) *Error {
	return &Error{Code: "project_alias_conflict", RPC: RPCProjectAliasConflict, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Alias %s already belongs to project %s", alias, owner),
		Data:    map[string]any{"alias": alias, "existing_project_id": owner}}
}

func cursorError(code, name, message string) *Error {
	return &Error{Code: code, RPC: RPCInvalidCursor, HTTP: http.StatusConflict, Message: message,
		Data: map[string]any{"cursor": name}}
}

func CursorRegression(name, current, next string) *Error {
	return cursorError("cursor_regression", name,
		fmt.Sprintf("Cursor %s cannot move backwards from %s to %s", name, current, next))
}

func CursorConflict(name string, expected, actual *string) *Error {
	return cursorError("cursor_conflict", name,
		fmt.Sprintf("Cursor %s compare-and-swap failed: expected %s, actual %s", name, nullable(expected), nullable(actual)))
}

func CursorEventNotFound(id string) *Error {
	return &Error{Code: "cursor_event_not_found", RPC: RPCInvalidCursor, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Cursor cannot reference unknown event %s", id), Data: map[string]any{"event_id": id}}
}

func InvalidBlobKey(key, reason string) *Error {
	return &Error{Code: "invalid_blob_key", RPC: RPCInvalidParams, HTTP: http.StatusBadRequest,
		Message: fmt.Sprintf("Invalid blob key %s: %s", quote(key), reason), Data: map[string]any{"key": key}}
}

func BlobNotFound(key string) *Error {
	return &Error{Code: "blob_not_found", RPC: RPCHubError, HTTP: http.StatusNotFound,
		Message: fmt.Sprintf("Blob %s does not exist", key), Data: map[string]any{"key": key}}
}

func NodeAlreadyRegistered(id string) *Error {
	return &Error{Code: "node_already_registered", RPC: RPCNodeConflict, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Node %s is already registered on another connection", id), Data: map[string]any{"node_id": id}}
}

func NodeNotFound(id string) *Error {
	return &Error{Code: "node_not_found", RPC: RPCNodeOffline, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Node %s is not connected", id), Data: map[string]any{"node_id": id}}
}

func NodeDisconnected(id string) *Error {
	return &Error{Code: "node_disconnected", RPC: RPCNodeOffline, HTTP: http.StatusBadGateway,
		Message: fmt.Sprintf("Node %s disconnected before responding", id), Data: map[string]any{"node_id": id}}
}

func NodeEpochConflict(id string, epoch int64) *Error {
	return &Error{Code: "node_epoch_conflict", RPC: RPCNodeConflict, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Node %s is already registered with an epoch newer than %d", id, epoch),
		Data:    map[string]any{"node_id": id, "epoch": epoch}}
}

func StaleNodeEpoch(id string, epoch int64) *Error {
	return &Error{Code: "stale_node_epoch", RPC: RPCForbidden, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Node %s connection epoch %d is no longer active", id, epoch),
		Data:    map[string]any{"node_id": id, "epoch": epoch}}
}

func NodeProjectPathUnavailable(nodeID, projectID string) *Error {
	return &Error{Code: "project_path_unavailable", RPC: RPCProjectPathUnavailable, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Node %s has no local path registered for project %s", nodeID, projectID),
		Data:    map[string]any{"node_id": nodeID, "project_id": projectID}}
}

func SessionBindingConflict(sessionID, existing, requested string) *Error {
	return &Error{Code: "session_binding_conflict", RPC: RPCNodeConflict, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Session %s is already owned by node %s; node %s cannot claim it", sessionID, existing, requested),
		Data:    map[string]any{"session_id": sessionID, "existing_node_id": existing, "requested_node_id": requested}}
}

func SessionNotFound(id string) *Error {
	return &Error{Code: "session_not_found", RPC: RPCSessionNotFound, HTTP: http.StatusNotFound,
		Message: fmt.Sprintf("Session %s is not known to the Hub", id), Data: map[string]any{"session_id": id}}
}

func WriterLockConflict(sessionID, lockedBy, acquiredAt string) *Error {
	return &Error{Code: "writer_lock_conflict", RPC: RPCWriterLockConflict, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("Session %s already has an active writer (%s) since %s", sessionID, lockedBy, acquiredAt),
		Data:    map[string]any{"session_id": sessionID, "locked_by": lockedBy, "acquired_at": acquiredAt}}
}

func AlreadySubscribed(sessionID string) *Error {
	return &Error{Code: "already_subscribed", RPC: RPCAlreadySubscribed, HTTP: http.StatusConflict,
		Message: fmt.Sprintf("This connection is already subscribed to session %s", sessionID),
		Data:    map[string]any{"session_id": sessionID}}
}
