package definitions

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/digest"
	"github.com/minetake01/pi-nest/backend/internal/mcptools"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

func legacyFile(path, content string) File {
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	return File{Path: path, ContentBase64: &encoded}
}

type archiveData struct {
	digest string
	files  []File
	data   []byte
}

func pack(t *testing.T, files ...File) archiveData {
	t.Helper()
	data, metadata, err := PackInlineFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	return archiveData{digest: digest.Of(data), files: metadata, data: data}
}

func fetcher(archives ...archiveData) Fetch {
	byDigest := map[string][]byte{}
	for _, archive := range archives {
		byDigest[archive.digest] = archive.data
	}
	return func(_ context.Context, digest string) ([]byte, error) {
		data, ok := byDigest[digest]
		if !ok {
			return nil, fmt.Errorf("no archive %s", digest)
		}
		return data, nil
	}
}

func folderSkill(id string, archive archiveData) Skill {
	return Skill{ID: id, Name: id, Source: "folder", Archive: archive.digest, Files: archive.files}
}

func TestInstallWritesFolderSkillsAndMcpConfig(t *testing.T) {
	stateDir := t.TempDir()
	skill := pack(t, legacyFile("SKILL.md", "body"))
	server := pack(t, legacyFile("server.js", "console.log('mcp')"))
	err := Install(context.Background(),
		[]Skill{folderSkill("review", skill)},
		[]McpServer{{
			ID: "tools", Name: "tools",
			Command: []string{"node", "${MCP_DIR}/server.js"},
			Env:     map[string]string{"MCP_HOME": "${MCP_DIR}"},
			Archive: server.digest, Files: server.files, TimeoutSeconds: 300,
		}}, stateDir, fetcher(skill, server), nil)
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
	if len(configs) != 1 || configs[0].Server != "tools" || configs[0].TimeoutSeconds != 300 || configs[0].Env["MCP_HOME"] != mcpDir ||
		filepath.Clean(configs[0].Command[1]) != filepath.Join(mcpDir, "server.js") {
		t.Fatalf("configs = %+v", configs)
	}
}

func TestTheTimeoutOfAServerHasLimits(t *testing.T) {
	for seconds, ok := range map[int]bool{-1: false, 0: true, 1: true, 1800: true, 1801: false} {
		err := McpServer{ID: "tools", Command: []string{"node"}, TimeoutSeconds: seconds}.check()
		if (err == nil) != ok {
			t.Errorf("%d seconds: %v", seconds, err)
		}
	}
}

func TestInstallUsesTheCachedArchiveForAnUnchangedDigest(t *testing.T) {
	stateDir := t.TempDir()
	archive := pack(t, legacyFile("SKILL.md", "body"))
	calls := 0
	fetch := func(ctx context.Context, digest string) ([]byte, error) {
		calls++
		return fetcher(archive)(ctx, digest)
	}
	for range 2 {
		if err := Install(context.Background(), []Skill{folderSkill("review", archive)}, nil, stateDir, fetch, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("archive fetched %d times", calls)
	}
}

func TestInstallLetsLegacyInlineFilesThrough(t *testing.T) {
	stateDir := t.TempDir()
	skill := Skill{ID: "legacy", Name: "legacy", Source: "folder", Files: []File{legacyFile("SKILL.md", "old body")}}
	if err := Install(context.Background(), []Skill{skill}, nil, stateDir, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "skills", "legacy", "SKILL.md"))
	if err != nil || string(raw) != "old body" {
		t.Fatalf("SKILL.md = %q, %v", raw, err)
	}
}

func TestInstallRefusesAnArchiveThatEscapesItsFolder(t *testing.T) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	header := &zip.FileHeader{Name: "../outside.txt", Method: zip.Deflate}
	out, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := out.Write([]byte("bad")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	data := buffer.Bytes()
	name := digest.Of(data)
	stateDir := t.TempDir()
	skill := Skill{ID: "bad", Name: "bad", Source: "folder", Archive: name, Files: []File{{Path: "SKILL.md", Size: 3}}}
	logs := ""
	err = Install(context.Background(), []Skill{skill}, nil, stateDir, func(context.Context, string) ([]byte, error) { return data, nil }, func(line string) { logs += line })
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !strings.Contains(logs, "skipped") {
		t.Fatalf("the escaping archive was not refused: %q", logs)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "skills", "outside.txt")); !os.IsNotExist(err) {
		t.Fatalf("a file escaped its folder: %v", err)
	}
}

func TestInstallRunsInstallCommandAndFindsSkill(t *testing.T) {
	stateDir := t.TempDir()
	command := `mkdir -p "$PINEST_SKILL_DIR/nested" && printf 'installed' > "$PINEST_SKILL_DIR/nested/SKILL.md"`
	if runtime.GOOS == "windows" {
		command = `New-Item -ItemType Directory -Force -Path "$env:PINEST_SKILL_DIR\nested" | Out-Null; Set-Content -Path "$env:PINEST_SKILL_DIR\nested\SKILL.md" -Value "installed"`
	}
	skill := Skill{ID: "installed", Name: "installed", Source: "command", InstallCommand: &command}
	if err := Install(context.Background(), []Skill{skill}, nil, stateDir, nil, nil); err != nil {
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
	archive := pack(t, legacyFile("SKILL.md", "body"))
	if err := Install(context.Background(), []Skill{folderSkill("gone", archive)}, nil, stateDir, fetcher(archive), nil); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), nil, nil, stateDir, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "skills", "gone")); !os.IsNotExist(err) {
		t.Fatalf("deleted skill still exists: %v", err)
	}
}

func TestInstallStaysInItsFolder(t *testing.T) {
	for _, skill := range []Skill{
		{ID: "bad", Name: "bad", Source: "folder", Files: []File{legacyFile("../outside.txt", "bad")}},
		{ID: "../outside", Name: "bad", Source: "folder", Files: []File{legacyFile("SKILL.md", "bad")}},
	} {
		if err := Install(context.Background(), []Skill{skill}, nil, t.TempDir(), nil, nil); err == nil {
			t.Errorf("installed %+v", skill)
		}
	}
}

func TestFolderIsPackedDeterministicallyAndUnpacked(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: \"Reviewer\"\ndescription: 'Checks a change'\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte(skill), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "scripts", "run.sh"), []byte("echo hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := InspectFolder(root)
	if err != nil || len(files) != 2 || files[0].Path != "SKILL.md" || files[1].Path != "scripts/run.sh" {
		t.Fatalf("InspectFolder = %+v %v", files, err)
	}
	data, metadata, err := PackFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	again, _, err := PackFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	if digest.Of(data) != digest.Of(again) {
		t.Fatal("the same folder made a different archive")
	}
	target := t.TempDir()
	if err := ExtractArchive(data, digest.Of(data), target); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(target, "scripts", "run.sh"))
	if err != nil || string(raw) != "echo hi\n" {
		t.Fatalf("extracted = %q %v", raw, err)
	}
	if len(metadata) != 2 || metadata[0].Path != "SKILL.md" || metadata[0].ContentBase64 != nil {
		t.Fatalf("metadata = %+v", metadata)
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
			return Bundle{}, err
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
	for name := range two.Items {
		two.Items[name] += " "
		break
	}
	if _, err := two.Open(registry); err == nil {
		t.Error("an altered definition was accepted")
	}
}

func TestReplaceMovesInlineFilesIntoAnArchiveInOneStep(t *testing.T) {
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
	legacy, err := json.Marshal(Skill{
		ID: "a", Name: "a", Source: "folder",
		Files: []File{legacyFile("SKILL.md", "body")},
	})
	if err != nil {
		t.Fatal(err)
	}
	placed, err := Bundle{}.Put(gui, Manifest{}, KindSkill, "a", legacy)
	if err != nil {
		t.Fatal(err)
	}
	one, err := Bundle{}.Apply(placed, registry)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := one.Open(registry)
	if err != nil {
		t.Fatal(err)
	}
	archive := pack(t, legacyFile("SKILL.md", "body"))
	raw, err := json.Marshal(Skill{Name: "a", Source: "folder", Archive: archive.digest, Files: archive.files})
	if err != nil {
		t.Fatal(err)
	}
	update, err := one.Replace(gui, manifest, map[Ref]json.RawMessage{{Kind: KindSkill, ID: "a"}: raw})
	if err != nil {
		t.Fatal(err)
	}
	next, err := one.Apply(update, registry)
	if err != nil {
		t.Fatal(err)
	}
	nextManifest, err := next.Open(registry)
	if err != nil {
		t.Fatal(err)
	}
	skills, err := next.Skills(nextManifest)
	if err != nil || len(skills) != 1 {
		t.Fatalf("skills = %+v %v", skills, err)
	}
	if nextManifest.Version != 2 || skills[0].Archive != archive.digest || skills[0].Version != 1 ||
		len(skills[0].Files) != 1 || skills[0].Files[0].ContentBase64 != nil {
		t.Fatalf("upgraded skill = %+v, manifest %+v", skills[0], nextManifest)
	}
	if len(next.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(next.Items))
	}
}
