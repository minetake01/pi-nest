package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

func TestTheSystemPromptKeepsInstructionFilesApartAndTheNearestLast(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "project")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	outer, inner := filepath.Join(root, "AGENTS.md"), filepath.Join(cwd, "AGENTS.md")
	for path, content := range map[string]string{outer: "# Style\nouter rule\n", inner: "# Style\ninner rule\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rt := New(config.Config{StateDir: t.TempDir(), HostOS: "linux"}, nil)
	session := agent.NewSession("s", "n", cwd, nil, model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAI, Model: "gpt-test"})
	prompt, err := rt.systemPrompt(session)(session)
	if err != nil {
		t.Fatal(err)
	}
	at := 0
	for _, want := range []string{
		"the model gpt-test.\nWorking directory: " + cwd + "\n",
		"<project_instructions path=\"" + outer + "\">\n# Style\nouter rule\n</project_instructions>",
		"<project_instructions path=\"" + inner + "\">\n# Style\ninner rule\n</project_instructions>",
	} {
		found := strings.Index(prompt[at:], want)
		if found < 0 {
			t.Fatalf("%q is missing or out of order in:\n%s", want, prompt)
		}
		at += found + len(want)
	}
}
