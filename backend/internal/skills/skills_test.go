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

func TestOnlyAPairOfQuotesIsTakenOffAValue(t *testing.T) {
	for value, want := range map[string]string{
		`"quoted"`: `quoted`,
		`'quoted'`: `quoted`,
		`""`:       ``,
		`''`:       ``,
		`"`:        `"`,
		`'`:        `'`,
		`"opened`:  `"opened`,
		`closed"`:  `closed"`,
		`'opened`:  `'opened`,
		`closed'`:  `closed'`,
		`"mixed'`:  `"mixed'`,
		`'mixed"`:  `'mixed"`,
	} {
		if got := parseFrontmatter("description: " + value)["description"]; got != want {
			t.Errorf("%s is read as %s, want %s", value, got, want)
		}
	}
}

func TestAValueCanTakeSeveralLines(t *testing.T) {
	for name, front := range map[string]string{
		"folded":  "description: >-\n  Checks a change.\n\n  Use it: always\nname: review",
		"literal": "description: |\n  Checks a change.\n  Use it: always\nname: review",
		"plain":   "description: Checks a change.\n  Use it: always\nname: review",
		"quoted":  "description: \"Checks a change.\n  Use it: always\"\nname: review",
		"nested":  "description: 'Checks a change. Use it: always'\nname: review\nmetadata:\n  name: other\n  description: other",
	} {
		fields := parseFrontmatter(front)
		if fields["description"] != "Checks a change. Use it: always" || fields["name"] != "review" {
			t.Errorf("%s: %q", name, fields)
		}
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

func names(skills []Skill) string {
	result := []string{}
	for _, skill := range skills {
		result = append(result, skill.Name)
	}
	return strings.Join(result, " ")
}

func TestANameThatIsAPathIsRefused(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "slash", "name: ../other", "body")
	writeSkill(t, root, "backslash", `name: ..\other`, "body")
	writeSkill(t, root, "good", "name: good", "body")
	for _, folder := range []string{"slash", "backslash"} {
		if skill, err := Load(filepath.Join(root, folder)); err == nil {
			t.Errorf("a skill is named %q", skill.Name)
		}
	}
	if got := names(LoadDir(root, "hub")); got != "good" {
		t.Fatalf("skills = %q", got)
	}
}

func TestSkillsAreInTheOrderOfTheirNames(t *testing.T) {
	// The folders are in another order than the names.
	hub, project := t.TempDir(), t.TempDir()
	writeSkill(t, hub, "1", "name: delta", "body")
	writeSkill(t, hub, "2", "name: bravo", "body")
	writeSkill(t, hub, "3", "name: echo", "body")
	writeSkill(t, project, "1", "name: charlie", "body")
	writeSkill(t, project, "2", "name: alpha", "body")
	if got := names(LoadDir(hub, "hub")); got != "bravo delta echo" {
		t.Errorf("loaded = %q", got)
	}
	if got := names(Merge(LoadDir(hub, "hub"), LoadDir(project, "project"))); got != "alpha bravo charlie delta echo" {
		t.Errorf("merged = %q", got)
	}
}

func TestAFolderAddsItsOwnSkills(t *testing.T) {
	hub, cwd := t.TempDir(), t.TempDir()
	writeSkill(t, hub, "review", "name: review\ndescription: hub version", "body")
	writeSkill(t, filepath.Join(cwd, ".agents", "skills"), "review", "name: review\ndescription: project version", "body")
	writeSkill(t, filepath.Join(cwd, ".agents", "skills"), "deploy", "name: deploy", "body")
	if got := For(hub, ""); names(got) != "review" || got[0].Description != "hub version" {
		t.Errorf("without a folder: %+v", got)
	}
	if got := For(hub, cwd); names(got) != "deploy review" || got[1].Description != "project version" {
		t.Errorf("in the folder: %+v", got)
	}
}

func TestAnEmptyFrontmatterIsNotPartOfTheBody(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "plain", "", "body")
	skill, err := Load(filepath.Join(root, "plain"))
	if err != nil || skill.Name != "plain" || skill.Body != "body" {
		t.Fatalf("skill = %+v, err = %v", skill, err)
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
