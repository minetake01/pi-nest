package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/spill"
)

// bigOutputCommand prints more than the shell answer keeps inline.
func bigOutputCommand(name string) string {
	if name == "pwsh" {
		return "1..20000 | ForEach-Object { \"line $_\" }"
	}
	return "seq -f 'line %.0f' 1 20000"
}

func TestAShellOutputThatOutgrowsTheAnswerIsSpilled(t *testing.T) {
	name, _, _ := testShell(t)
	spills, err := spill.Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	tool, err := NewShellTool(name)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvironment(t)
	env.Spills = spills
	env.SessionID = "session-spill"
	result := executeTool(t, tool, env, mustJSON(t, map[string]any{"command": bigOutputCommand(name)}))
	if result.IsError {
		t.Fatalf("the shell reported an error: %+v", result)
	}
	if !strings.Contains(result.Text, "Full output: ") {
		t.Fatalf("the truncated answer names no full output: %q", tail(result.Text, 200))
	}
	marker := "Full output: "
	locator := result.Text[strings.Index(result.Text, marker)+len(marker):]
	if end := strings.IndexAny(locator, "\r\n"); end >= 0 {
		locator = locator[:end]
	}
	locator = strings.TrimRight(strings.TrimSpace(locator), "]")
	full, err := os.ReadFile(locator)
	if err != nil {
		t.Fatalf("read the spilled output %q: %v", locator, err)
	}
	if !strings.Contains(string(full), "\nline 20000") && !strings.Contains(string(full), "\r\nline 20000") {
		t.Fatal("the spill file does not hold the whole output")
	}
	// The file the answer names lives in the session's spill directory, not
	// in a scratch place the node later forgets.
	if !strings.Contains(strings.ReplaceAll(locator, `\`, "/"), "/session-") {
		t.Fatalf("the spill file is not in a per-session directory: %s", locator)
	}
}

func tail(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return text[len(text)-n:]
}
