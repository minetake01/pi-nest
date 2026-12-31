package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestATitleSaysWhatACallIsAbout(t *testing.T) {
	for input, want := range map[string]string{
		`{"path":"a.go","edits":[]}`:                     "a.go",
		`{"command":" go test ./...\necho done"}`:        "go test ./...…",
		`{"command":"` + strings.Repeat("長", 300) + `"}`: strings.Repeat("長", titleLength) + "…",
		`{"pattern":"*.go"}`:                             "*.go",
		`{"action": "stop", "id": "job-1"}`:              `{"action":"stop","id":"job-1"}`,
		`{}`:                                             "",
		`[1]`:                                            "",
	} {
		if got := Title(json.RawMessage(input)); got != want {
			t.Errorf("%s = %q, want %q", input, got, want)
		}
	}
}
