package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Skill struct {
	Name           string
	Description    string
	Dir            string
	Body           string
	UserInvocable  bool
	ModelInvocable bool
	Source         string
}

// FileName is the file that makes a folder a skill.
const FileName = "SKILL.md"

// For returns the skills that apply in a folder: those of the Hub and, in front
// of them, the project's own. Without a folder there is no project.
func For(hubDir, cwd string) []Skill {
	hub := LoadDir(hubDir, "hub")
	if cwd == "" {
		return hub
	}
	return Merge(hub, LoadDir(filepath.Join(cwd, ".agents", "skills"), "project"))
}

// LoadDir reads every <name>/SKILL.md under dir. A missing directory is not an
// error; a malformed skill is skipped so one bad skill cannot block the node.
func LoadDir(dir, source string) []Skill {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	result := make([]Skill, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skill, err := Load(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		skill.Source = source
		if skill.Description == "" {
			skill.Description = skill.Name
		}
		result = append(result, skill)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

// Load reads the skill in a folder, which has to have SKILL.md at its top.
func Load(dir string) (Skill, error) {
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return Skill{}, errors.New("フォルダの直下に SKILL.md がありません")
	}
	if err != nil {
		return Skill{}, err
	}
	front, body := splitFrontmatter(string(raw))
	fields := parseFrontmatter(front)
	name := strings.TrimSpace(fields["name"])
	if name == "" {
		name = filepath.Base(filepath.Clean(dir))
	}
	if name == "" || strings.ContainsAny(name, "/\\") {
		return Skill{}, fmt.Errorf("スキルの名前 %q は使えません", name)
	}
	skill := Skill{
		Name:           name,
		Description:    strings.TrimSpace(fields["description"]),
		Dir:            dir,
		Body:           body,
		UserInvocable:  parseBoolDefault(fields["user-invocable"], true),
		ModelInvocable: !parseBoolDefault(fields["disable-model-invocation"], false),
	}
	return skill, nil
}

func splitFrontmatter(raw string) (front, body string) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", normalized
	}
	rest := normalized[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", normalized
	}
	front = rest[:end]
	body = rest[end+len("\n---"):]
	body = strings.TrimPrefix(body, "\n")
	return front, body
}

// blockStart stands in place of a value whose text follows on indented lines.
var blockStart = regexp.MustCompile(`^[>|][-+0-9]*$`)

// parseFrontmatter reads the keys at the top level. It takes less than YAML has,
// but also what YAML refuses and people write, such as a colon within a value.
// A value on several lines becomes one line.
func parseFrontmatter(front string) map[string]string {
	fields := make(map[string]string)
	current := ""
	for _, line := range strings.Split(front, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if current != "" && (line[0] == ' ' || line[0] == '\t') {
			if blockStart.MatchString(fields[current]) {
				fields[current] = ""
			}
			fields[current] = strings.TrimSpace(fields[current] + " " + trimmed)
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		current = strings.TrimSpace(key)
		fields[current] = strings.TrimSpace(value)
	}
	for key, value := range fields {
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			fields[key] = value[1 : len(value)-1]
		}
	}
	return fields
}

func parseBoolDefault(value string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		return true
	case "false":
		return false
	default:
		return fallback
	}
}

// Merge layers skills by name. Later layers win; project is passed last.
func Merge(layers ...[]Skill) []Skill {
	byName := make(map[string]Skill)
	for _, layer := range layers {
		for _, skill := range layer {
			byName[skill.Name] = skill
		}
	}
	result := make([]Skill, 0, len(byName))
	for _, skill := range byName {
		result = append(result, skill)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func (s Skill) Expand() string {
	return strings.ReplaceAll(s.Body, "${CLAUDE_SKILL_DIR}", s.Dir)
}

// Invoked is what the model reads after the message in which the user ran the
// skill as a command. The tag keeps the file's words apart from the user's.
func (s Skill) Invoked() string {
	return fmt.Sprintf("The user loaded the skill below with /%s. Follow its instructions for what the user wrote with the command. Relative paths in it start from %s.\n\n<skill name=\"%s\" path=\"%s\">\n%s\n</skill>",
		s.Name, s.Dir, s.Name, filepath.Join(s.Dir, FileName), strings.TrimSpace(s.Expand()))
}

// AvailableSection lists only skills the model is allowed to invoke.
func AvailableSection(skills []Skill) string {
	lines := make([]string, 0)
	for _, skill := range skills {
		if !skill.ModelInvocable {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s: %s (read %s)", skill.Name, skill.Description, filepath.Join(skill.Dir, FileName)))
	}
	if len(lines) == 0 {
		return ""
	}
	return "<available_skills>\n" + strings.Join(lines, "\n") + "\n</available_skills>"
}

type Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source,omitempty"`
}

func Commands(skills []Skill) []Command {
	result := []Command{{Name: "compact", Description: "Compact the conversation into a summary", Source: "builtin"}}
	for _, skill := range skills {
		if !skill.UserInvocable {
			continue
		}
		result = append(result, Command{Name: skill.Name, Description: skill.Description, Source: skill.Source})
	}
	return result
}

func Find(skills []Skill, name string) (Skill, bool) {
	for _, skill := range skills {
		if skill.Name == name {
			return skill, true
		}
	}
	return Skill{}, false
}
