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

	"github.com/minetake01/pi-nest/backend/internal/mcptools"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

func file(path, content string) File {
	return File{Path: path, ContentBase64: base64.StdEncoding.EncodeToString([]byte(content))}
}

func folderSkill(id string, files ...File) Skill {
	return Skill{ID: id, Name: id, Source: "folder", Files: files}
}

func TestInstallWritesFolderSkillsAndMcpConfig(t *testing.T) {
	stateDir := t.TempDir()
	err := Install(context.Background(),
		[]Skill{folderSkill("review", file("SKILL.md", "body"))},
		[]McpServer{{
			ID: "tools", Name: "tools",
			Command: []string{"node", "${MCP_DIR}/server.js"},
			Env:     map[string]string{"MCP_HOME": "${MCP_DIR}"},
			Files:   []File{file("server.js", "console.log('mcp')")},
		}}, stateDir, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	mcpDir := filepath.Join(stateDir, "mcp", "tools")
	for _, path := range []string{filepath.Join(stateDir, "skills", "review", "SKILL.md"), filepath.Join(mcpDir, "server.js")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "mcp-servers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var configs []mcptools.ServerConfig
	if err := json.Unmarshal(raw, &configs); err != nil {
		t.Fatal(err)
	}
	if len(configs) != 1 || configs[0].Server != "tools" || configs[0].Env["MCP_HOME"] != mcpDir ||
		filepath.Clean(configs[0].Command[1]) != filepath.Join(mcpDir, "server.js") {
		t.Fatalf("configs = %+v", configs)
	}
}

func TestInstallRunsInstallCommandAndFindsSkill(t *testing.T) {
	stateDir := t.TempDir()
	command := `mkdir -p "$PINEST_SKILL_DIR/nested" && printf 'installed' > "$PINEST_SKILL_DIR/nested/SKILL.md"`
	if runtime.GOOS == "windows" {
		command = `New-Item -ItemType Directory -Force -Path "$env:PINEST_SKILL_DIR\nested" | Out-Null; Set-Content -Path "$env:PINEST_SKILL_DIR\nested\SKILL.md" -Value "installed"`
	}
	skill := Skill{ID: "installed", Name: "installed", Source: "command", InstallCommand: &command}
	if err := Install(context.Background(), []Skill{skill}, nil, stateDir, nil); err != nil {
		t.Fatalf("Install: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(stateDir, "skills", "installed", "SKILL.md"))
	if err != nil {
		t.Fatalf("installed skill missing: %v", err)
	}
	if strings.TrimSpace(string(content)) != "installed" {
		t.Fatalf("content = %q", content)
	}
}

func TestInstallRemovesDeletedSkills(t *testing.T) {
	stateDir := t.TempDir()
	if err := Install(context.Background(), []Skill{folderSkill("gone", file("SKILL.md", "body"))}, nil, stateDir, nil); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), nil, nil, stateDir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "skills", "gone")); !os.IsNotExist(err) {
		t.Fatalf("deleted skill still exists: %v", err)
	}
}

func TestInstallStaysInItsFolder(t *testing.T) {
	for _, skill := range []Skill{folderSkill("bad", file("../outside.txt", "bad")), folderSkill("../outside", file("SKILL.md", "bad"))} {
		if err := Install(context.Background(), []Skill{skill}, nil, t.TempDir(), nil); err == nil {
			t.Errorf("installed %+v", skill)
		}
	}
}

func TestOnlyWhatARegisteredGUISignedIsTaken(t *testing.T) {
	key := func() *trust.Key {
		key, err := trust.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	hub, gui := key(), key()
	_, codes, err := trust.NewCodes(hub.ID(), gui.ID())
	if err != nil {
		t.Fatal(err)
	}
	first, err := trust.Found(gui, "PC", hub.ID(), codes)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := trust.ReadLog([]trust.Signed{first})
	if err != nil {
		t.Fatal(err)
	}
	add := func(bundle Bundle, signer *trust.Key, id string) (Bundle, error) {
		manifest, err := bundle.Open(registry)
		if err != nil {
			t.Fatal(err)
		}
		update, err := bundle.Put(signer, manifest, KindSkill, id, json.RawMessage(`{"name":"x","source":"folder"}`))
		if err != nil {
			t.Fatal(err)
		}
		return bundle.Apply(update, registry)
	}
	one, err := add(Bundle{}, gui, "a")
	if err != nil {
		t.Fatal(err)
	}
	two, err := add(one, gui, "b")
	if err != nil || len(two.Items) != 2 {
		t.Fatalf("second definition: %d items, %v", len(two.Items), err)
	}
	if _, err := add(two, hub, "c"); err == nil {
		t.Error("the Hub defined a skill")
	}
	manifest, _ := one.Open(registry)
	late, err := one.Put(gui, manifest, KindSkill, "late", json.RawMessage(`{"name":"x","source":"folder"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := two.Apply(late, registry); err == nil {
		t.Error("an edit of an older state replaced a newer one")
	}
	for digest := range two.Items {
		two.Items[digest] += " "
		break
	}
	if _, err := two.Open(registry); err == nil {
		t.Error("an altered definition was accepted")
	}
}
