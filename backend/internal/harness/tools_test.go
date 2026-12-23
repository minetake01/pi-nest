package harness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/hubclient"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

func TestHarnessToolsCallHubEndpointWithProject(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/harness-tools" || r.Header.Get("Authorization") != "Bearer token" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"units":[]}}`))
	}))
	defer server.Close()

	client := hubclient.NewClient(server.URL, "token", server.Client())
	native := NewTools(client)
	if len(native) != 7 {
		t.Fatalf("tools = %d", len(native))
	}
	projectID := "project-1"
	env := &tools.Environment{Cwd: t.TempDir(), ProjectID: &projectID}
	var search tools.Tool
	for _, tool := range native {
		if tool.Name() == "memory_search" {
			search = tool
		}
	}
	if search == nil {
		t.Fatal("memory_search not found")
	}
	result, err := search.Execute(context.Background(), json.RawMessage(`{"query":"build steps","limit":5}`), env)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.IsError || result.Text != `{"units":[]}` {
		t.Fatalf("result = %+v", result)
	}
	if received["name"] != "memory_search" || received["project_id"] != "project-1" {
		t.Fatalf("received = %+v", received)
	}
	args, _ := received["args"].(map[string]any)
	if args["query"] != "build steps" {
		t.Fatalf("args = %+v", args)
	}
}
