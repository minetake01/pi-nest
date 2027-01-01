package harness

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/tools"
)

type asked struct {
	name    string
	args    map[string]any
	project *string
}

func (a *asked) HarnessTool(_ context.Context, name string, args map[string]any, project *string) (json.RawMessage, error) {
	a.name, a.args, a.project = name, args, project
	return json.RawMessage(`{"units":[]}`), nil
}

func TestAToolAsksForItsProject(t *testing.T) {
	caller, project := &asked{}, "project-1"
	native := NewTools(caller)
	if len(native) != len(Definitions) {
		t.Fatalf("tools = %d", len(native))
	}
	at := slices.IndexFunc(native, func(tool tools.Tool) bool { return tool.Name() == "memory_search" })
	result, err := native[at].Execute(context.Background(), json.RawMessage(`{"query":"build steps"}`), &tools.Environment{ProjectID: &project})
	if err != nil || result.IsError || result.Text != `{"units":[]}` {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if caller.name != "memory_search" || caller.args["query"] != "build steps" || caller.project != &project {
		t.Fatalf("asked = %+v", caller)
	}
}
