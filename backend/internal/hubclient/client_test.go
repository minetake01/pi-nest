package hubclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/conn"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// serve answers as a Hub that the client knows.
func serve(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	hub, err := trust.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	own, err := trust.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	if server.TLS, err = hub.ServerTLS(); err != nil {
		t.Fatal(err)
	}
	server.StartTLS()
	client, err := Dial(own, server.URL, hub.ID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.CloseIdle(); server.Close() })
	return client
}

func refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":{"code":"` + code + `","message":"no"}}`))
}

func TestAnEventTheHubAlreadyHasCountsAsDelivered(t *testing.T) {
	var got []domain.Event
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var event domain.Event
		_ = json.NewDecoder(r.Body).Decode(&event)
		switch event.EventID {
		case "known":
			refuse(w, http.StatusConflict, "duplicate_event")
		case "foreign":
			refuse(w, http.StatusConflict, "session_binding_conflict")
		default:
			got = append(got, event)
		}
	})
	for id, want := range map[string]bool{"new": true, "known": true, "foreign": false} {
		event := domain.Event{EventID: id, SessionID: "s", Actor: domain.ActorUser, Kind: "user_message", Payload: domain.Object{"text": "hello"}}
		if err := client.AppendEvent(context.Background(), event); (err == nil) != want {
			t.Errorf("%s: %v", id, err)
		}
	}
	if len(got) != 1 || got[0].EventID != "new" || got[0].Payload["text"] != "hello" {
		t.Fatalf("the Hub got %+v", got)
	}
}

func TestANoAndNoAnswerAreToldApart(t *testing.T) {
	status := http.StatusBadGateway
	client := serve(t, func(w http.ResponseWriter, _ *http.Request) { refuse(w, status, "x") })
	var refused *conn.Error
	var away *conn.Unreachable
	if _, err := client.ListProjects(context.Background()); !errors.As(err, &refused) || !refused.Temporary() || errors.As(err, &away) {
		t.Fatalf("err = %v", err)
	}
	status = http.StatusBadRequest
	if _, err := client.ListProjects(context.Background()); !errors.As(err, &refused) || refused.Temporary() {
		t.Fatalf("err = %v", err)
	}
	client.URL = "https://127.0.0.1:1"
	if _, err := client.ListProjects(context.Background()); !errors.As(err, &away) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnotherDeviceIsNotTheHub(t *testing.T) {
	client := serve(t, func(http.ResponseWriter, *http.Request) {})
	key, _ := trust.NewKey()
	other, err := Dial(key, client.URL, key.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ListProjects(context.Background()); !errors.Is(err, trust.ErrOtherPeer) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnUnknownAddressIsNoProject(t *testing.T) {
	client := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alias") != "https://example.test/repo" {
			refuse(w, http.StatusBadRequest, "invalid_request")
			return
		}
		refuse(w, http.StatusNotFound, "project_not_found")
	})
	if project, err := client.FindProjectByAlias(context.Background(), "https://example.test/repo"); err != nil || project != nil {
		t.Fatalf("project = %+v, %v", project, err)
	}
}
