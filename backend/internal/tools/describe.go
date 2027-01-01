package tools

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/shell"
)

// titleLength keeps a title to what one line can show.
const titleLength = 200

// Title is what a person sees of a call in one line: its subject, and without one
// the input as it is. It is empty for a call without input.
func Title(arguments json.RawMessage) string {
	if subject := Subject(arguments); subject != "" {
		return subject
	}
	var input map[string]any
	var whole bytes.Buffer
	if json.Unmarshal(arguments, &input) != nil || len(input) == 0 || json.Compact(&whole, arguments) != nil {
		return ""
	}
	return line(whole.String())
}

// Subject says what a call is about: its command, its path or what it looks for.
// It is empty when the input has none of these.
func Subject(arguments json.RawMessage) string {
	var input map[string]any
	if json.Unmarshal(arguments, &input) != nil {
		return ""
	}
	for _, key := range []string{"command", "path", "file_path", "pattern", "query", "url"} {
		if text, _ := input[key].(string); strings.TrimSpace(text) != "" {
			return line(text)
		}
	}
	return ""
}

func line(text string) string {
	first, _, more := strings.Cut(strings.TrimSpace(text), "\n")
	if runes := []rune(first); len(runes) > titleLength {
		first, more = string(runes[:titleLength]), true
	}
	if more {
		first = strings.TrimSpace(first) + "…"
	}
	return first
}

// KindOf sorts a tool by what it does, for the record of its calls.
func KindOf(name string) string {
	switch {
	case name == "read":
		return "read"
	case name == "write" || name == "edit":
		return "edit"
	case shell.Known(name):
		return "execute"
	default:
		return "other"
	}
}
