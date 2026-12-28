package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, root, name, frontmatter, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	content := "---\n" + frontmatter + "\n---\n" + body
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDirReadsFrontmatterAndDefaults(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "deploy", "name: 'deploy'\ndescription: \"Deploy the app\"\n", "Run the deploy steps in ${CLAUDE_SKILL_DIR}.")
	skills := LoadDir(root, "project")
	if len(skills) != 1 {
		t.Fatalf("skills = %+v", skills)
	}
	skill := skills[0]
	if skill.Name != "deploy" || skill.Description != "Deploy the app" {
		t.Fatalf("skill = %+v", skill)
	}
	if !skill.UserInvocable || !skill.ModelInvocable {
		t.Fatalf("defaults = %+v", skill)
	}
	if expanded := skill.Expand(); !strings.Contains(expanded, filepath.Join(root, "deploy")) || strings.Contains(expanded, "CLAUDE_SKILL_DIR") {
		t.Fatalf("expanded = %q", expanded)
	}
}

func TestInvocationFlagsAreHonored(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "hidden", "name: hidden\ndescription: background\nuser-invocable: false", "body")
	writeSkill(t, root, "manual", "name: manual\ndescription: manual only\ndisable-model-invocation: true", "body")
	writeSkill(t, root, "both", "name: both\ndescription: neither\nuser-invocable: false\ndisable-model-invocation: true", "body")
	loaded := LoadDir(root, "hub")
	hidden, _ := Find(loaded, "hidden")
	manual, _ := Find(loaded, "manual")
	both, _ := Find(loaded, "both")
	if hidden.UserInvocable || !hidden.ModelInvocable {
		t.Fatalf("hidden = %+v", hidden)
	}
	if !manual.UserInvocable || manual.ModelInvocable {
		t.Fatalf("manual = %+v", manual)
	}
	if both.UserInvocable || both.ModelInvocable {
		t.Fatalf("both = %+v", both)
	}
	section := AvailableSection(loaded)
	if !strings.Contains(section, "hidden") || strings.Contains(section, "manual") || strings.Contains(section, "both") {
		t.Fatalf("section = %q", section)
	}
	commands := Commands(loaded)
	foundManual := false
	for _, command := range commands {
		if command.Name == "manual" {
			foundManual = true
		}
		if command.Name == "hidden" || command.Name == "both" {
			t.Fatalf("command list contains hidden skill: %+v", commands)
		}
	}
	if !foundManual || commands[0].Name != "compact" {
		t.Fatalf("commands = %+v", commands)
	}
}

func TestMergeLetsProjectOverrideHub(t *testing.T) {
	hubRoot := t.TempDir()
	projectRoot := t.TempDir()
	writeSkill(t, hubRoot, "review", "name: review\ndescription: hub version", "hub body")
	writeSkill(t, projectRoot, "review", "name: review\ndescription: project version", "project body")
	merged := Merge(LoadDir(hubRoot, "hub"), LoadDir(projectRoot, "project"))
	if len(merged) != 1 || merged[0].Description != "project version" || merged[0].Body != "project body" {
		t.Fatalf("merged = %+v", merged)
	}
}

func TestMalformedSkillIsSkipped(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "broken", "SKILL.md"), []byte("no frontmatter"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	skills := LoadDir(root, "hub")
	if len(skills) != 1 || skills[0].Name != "broken" || skills[0].Description != "broken" {
		t.Fatalf("skills = %+v", skills)
	}
	if _, err := Load(filepath.Join(root, "empty")); err == nil {
		t.Fatal("a folder without SKILL.md is a skill")
	}
}
