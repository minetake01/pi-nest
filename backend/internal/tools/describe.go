package tools

import (
	"encoding/json"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/shell"
)

// titleLength keeps a title to what one line can show.
const titleLength = 200

// Title says in a few words what a call is about: its command, its path or what
// it looks for. It is empty when the input has none of these.
func Title(arguments json.RawMessage) string {
	var input map[string]any
	if json.Unmarshal(arguments, &input) != nil {
		return ""
	}
	for _, key := range []string{"command", "path", "query", "url"} {
		text, _ := input[key].(string)
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		line, _, more := strings.Cut(text, "\n")
		if runes := []rune(line); len(runes) > titleLength {
			line, more = string(runes[:titleLength]), true
		}
		if more {
			line = strings.TrimSpace(line) + "…"
		}
		return line
	}
	return ""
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
