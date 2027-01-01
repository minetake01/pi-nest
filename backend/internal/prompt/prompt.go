// Package prompt writes what an agent is told before the conversation.
package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/skills"
)

// Place is what the prompt says about where and as what the agent works.
type Place struct {
	Model, Cwd, HostOS string
	Skills             []skills.Skill
}

type SectionKind string

const (
	// SectionBase is what Pod Harness itself says.
	SectionBase SectionKind = "base"
	// SectionInstructions is one AGENTS.md, named by its path.
	SectionInstructions SectionKind = "instructions"
	SectionSkills       SectionKind = "skills"
)

// Section is a part of the system prompt, by where it comes from.
type Section struct {
	Kind       SectionKind
	Name, Text string
}

func System(place Place) string {
	sections := Sections(place)
	texts := make([]string, len(sections))
	for index, section := range sections {
		texts[index] = section.Text
	}
	return strings.Join(texts, "\n\n")
}

// Sections reads the instruction files anew, so a change applies from the next
// model call.
func Sections(place Place) []Section {
	sections := []Section{}
	for _, text := range []string{
		"You are Pod Harness's coding agent. Complete the user's request with the available tools. When you change something, check that it works before you report it as done.",
		"Use the shell to list and search files, edit to change part of a file, and write for new files and complete rewrites.",
		"When a tool call fails, its result says why. Correct the cause before you try again, and do not report a failed step as done.",
		"To show the user an image file (PNG, JPEG, GIF, WebP, SVG), write it in your answer as Markdown: ![description](path). The path is absolute or relative to the working directory, uses forward slashes, and stands in <angle brackets> if it contains spaces. The file must exist when you answer. Images on the web appear only as links.",
		// What differs between sessions follows what does not, so that
		// providers can reuse the beginning.
		fmt.Sprintf("You are powered by the model %s.\nWorking directory: %s\nOperating system: %s", place.Model, place.Cwd, place.HostOS),
	} {
		sections = append(sections, Section{Kind: SectionBase, Text: text})
	}
	instructions := make([]Section, 0)
	for _, agentFile := range findAgentFiles(place.Cwd) {
		if data, err := os.ReadFile(agentFile); err == nil {
			// A tag, because the files have Markdown headings of their own.
			text := "<project_instructions path=\"" + agentFile + "\">\n" + strings.TrimSpace(string(data)) + "\n</project_instructions>"
			instructions = append(instructions, Section{Kind: SectionInstructions, Name: agentFile, Text: text})
		}
	}
	if len(instructions) > 0 {
		sections = append(sections, Section{Kind: SectionBase, Text: "Follow the AGENTS.md instructions below. Where they conflict, a later file overrides an earlier one, and what the user says in the conversation overrides them all."})
		sections = append(sections, instructions...)
	}
	if section := skills.AvailableSection(place.Skills); section != "" {
		sections = append(sections, Section{Kind: SectionSkills, Text: "Skills are instructions for particular kinds of work. When a description below matches the task, read that SKILL.md before you start and follow it. Relative paths in it start from its own directory.\n" + section})
	}
	return sections
}

func findAgentFiles(cwd string) []string {
	dir, err := filepath.Abs(cwd)
	if err != nil {
		return nil
	}
	found := make([]string, 0)
	for {
		candidate := filepath.Join(dir, "AGENTS.md")
		if _, err := os.Stat(candidate); err == nil {
			found = append(found, candidate)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	// Nearest file last: read from the root towards the project.
	for i, j := 0, len(found)-1; i < j; i, j = i+1, j-1 {
		found[i], found[j] = found[j], found[i]
	}
	return found
}
