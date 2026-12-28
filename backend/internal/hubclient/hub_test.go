package hubclient

import (
	"context"
	"encoding/json"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestNewUUIDv7HasVersionAndVariantBits(t *testing.T) {
	value, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	if len(value) != 36 || value[14] != '7' {
		t.Fatalf("uuid = %q", value)
	}
	switch value[19] {
	case '8', '9', 'a', 'b':
	default:
		t.Fatalf("variant nibble = %c", value[19])
	}
}

func TestClientAppendEventAndDuplicateConflict(t *testing.T) {
	var mu sync.Mutex
	events := make([]domain.Event, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/events" {
			http.NotFound(w, r)
			return
		}
		var event domain.Event
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if event.EventID == "duplicate" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"duplicate_event","message":"duplicate"}}`))
			return
		}
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client := NewClient(server.URL, server.Client())
	event := domain.Event{
		EventID:   "event-1",
		SessionID: "session-1",
		Actor:     domain.ActorUser,
		Kind:      "user_message",
		Payload:   domain.Object{"text": "hello"},
		Meta:      domain.EventMeta{NodeID: "node-1", HostOS: "linux"},
	}
	if err := client.AppendEvent(context.Background(), event); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	duplicate := event
	duplicate.EventID = "duplicate"
	if err := client.AppendEvent(context.Background(), duplicate); err != nil {
		t.Fatalf("duplicate AppendEvent: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].EventID != "event-1" {
		t.Fatalf("events = %+v", events)
	}
}

func TestProjectLookupNotFoundIsNil(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/projects/resolve" || r.URL.Query().Get("alias") != "https://example.test/repo" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	project, err := NewClient(server.URL, server.Client()).FindProjectByAlias(context.Background(), "https://example.test/repo")
	if err != nil {
		t.Fatal(err)
	}
	if project != nil {
		t.Fatalf("project = %+v", project)
	}
}

func TestAPIErrorMessage(t *testing.T) {
	err := &APIError{Status: 500, Code: "hub_error", Message: "boom"}
	if !strings.Contains(err.Error(), "hub_error") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error = %v", err)
	}
}

func TestPutSnapshotUsesDigestPathAndSurfacesFailure(t *testing.T) {
	var gotPath, gotMethod, gotBody string
	status := http.StatusCreated
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		data, _ := io.ReadAll(r.Body)
		gotBody = string(data)
		w.WriteHeader(status)
	}))
	defer server.Close()
	client := NewClient(server.URL, server.Client())
	if err := client.PutSnapshot(context.Background(), "abc123", []byte("snapshot")); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/api/snapshots/abc123" || gotBody != "snapshot" {
		t.Fatalf("request = %s %s %q", gotMethod, gotPath, gotBody)
	}
	status = http.StatusConflict
	if err := client.PutSnapshot(context.Background(), "abc123", []byte("snapshot")); err == nil {
		t.Fatal("a Hub conflict was ignored")
	}
}
