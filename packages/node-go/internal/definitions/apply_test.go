package definitions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/node-go/internal/mcptools"
)

func file(path, content string) File {
	return File{Path: path, ContentBase64: base64.StdEncoding.EncodeToString([]byte(content))}
}

func TestApplyWritesFolderSkillsAndMcpConfig(t *testing.T) {
	stateDir := t.TempDir()
	manifest := Manifest{
		Version: 1,
		Skills: []Skill{{
			ID: "review", Name: "review", Description: "Review changes", Source: "folder",
			Files: []File{file("SKILL.md", "---\nname: review\ndescription: Review changes\n---\nbody")},
		}},
		MCPServers: []McpServer{{
			ID: "tools", Name: "tools",
			Command: []string{"node", "${MCP_DIR}/server.js"},
			Env:     map[string]string{"MCP_HOME": "${MCP_DIR}"},
			Files:   []File{file("server.js", "console.log('mcp')")},
		}},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(context.Background(), data, stateDir, nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	skillFile := filepath.Join(stateDir, "skills", "review", "SKILL.md")
	if _, err := os.Stat(skillFile); err != nil {
		t.Fatalf("skill file missing: %v", err)
	}
	mcpServer := filepath.Join(stateDir, "mcp", "tools", "server.js")
	if _, err := os.Stat(mcpServer); err != nil {
		t.Fatalf("mcp file missing: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "mcp-servers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var configs []mcptools.ServerConfig
	if err := json.Unmarshal(raw, &configs); err != nil {
		t.Fatal(err)
	}
	if len(configs) != 1 || configs[0].Server != "tools" {
		t.Fatalf("configs = %+v", configs)
	}
	mcpDir := filepath.Join(stateDir, "mcp", "tools")
	if filepath.Clean(configs[0].Command[1]) != filepath.Join(mcpDir, "server.js") {
		t.Fatalf("command = %v", configs[0].Command)
	}
	if configs[0].Env["MCP_HOME"] != mcpDir {
		t.Fatalf("env = %v", configs[0].Env)
	}
}

func TestApplyRunsInstallCommandAndFindsSkill(t *testing.T) {
	stateDir := t.TempDir()
	command := `mkdir -p "$PINEST_SKILL_DIR/nested" && printf 'installed' > "$PINEST_SKILL_DIR/nested/SKILL.md"`
	if runtime.GOOS == "windows" {
		command = `New-Item -ItemType Directory -Force -Path "$env:PINEST_SKILL_DIR\nested" | Out-Null; Set-Content -Path "$env:PINEST_SKILL_DIR\nested\SKILL.md" -Value "installed"`
	}
	manifest := Manifest{Version: 1, Skills: []Skill{{
		ID: "installed", Name: "installed", Description: "Installed", Source: "command",
		InstallCommand: &command,
	}}}
	data, _ := json.Marshal(manifest)
	if err := Apply(context.Background(), data, stateDir, nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(stateDir, "skills", "installed", "SKILL.md"))
	if err != nil {
		t.Fatalf("installed skill missing: %v", err)
	}
	if strings.TrimSpace(string(content)) != "installed" {
		t.Fatalf("content = %q", content)
	}
}

func TestApplyRemovesDeletedSkills(t *testing.T) {
	stateDir := t.TempDir()
	first := Manifest{Version: 1, Skills: []Skill{{
		ID: "gone", Name: "gone", Description: "gone", Source: "folder",
		Files: []File{file("SKILL.md", "body")},
	}}}
	data, _ := json.Marshal(first)
	if err := Apply(context.Background(), data, stateDir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "skills", "gone")); err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(Manifest{Version: 1})
	if err := Apply(context.Background(), data, stateDir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "skills", "gone")); !os.IsNotExist(err) {
		t.Fatalf("deleted skill still exists: %v", err)
	}
}

func TestApplyRejectsEscapingFilePaths(t *testing.T) {
	stateDir := t.TempDir()
	manifest := Manifest{Version: 1, Skills: []Skill{{
		ID: "bad", Name: "bad", Description: "bad", Source: "folder",
		Files: []File{file("../outside.txt", "bad")},
	}}}
	data, _ := json.Marshal(manifest)
	if err := Apply(context.Background(), data, stateDir, nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(stateDir), "outside.txt")); !os.IsNotExist(err) {
		t.Fatal("file escaped the state directory")
	}
}

func TestApplyRejectsFileDigestMismatch(t *testing.T) {
	stateDir := t.TempDir()
	manifest := Manifest{Version: 1, Skills: []Skill{{
		ID: "bad-digest", Name: "bad-digest", Description: "bad", Source: "folder",
		Files: []File{{Path: "SKILL.md", ContentBase64: base64.StdEncoding.EncodeToString([]byte("body")), SHA256: "0000000000000000000000000000000000000000000000000000000000000000"}},
	}}}
	data, _ := json.Marshal(manifest)
	if err := Apply(context.Background(), data, stateDir, nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "skills", "bad-digest", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("a file with a mismatched digest was written")
	}
}
