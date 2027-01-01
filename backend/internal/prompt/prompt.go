// Package prompt writes what an agent is told before the conversation.
package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	Kind SectionKind `json:"kind"`
	Name string      `json:"name,omitempty"`
	Text string      `json:"text"`
}

// Join makes the system prompt of its sections.
func Join(sections []Section) string {
	texts := make([]string, len(sections))
	for index, section := range sections {
		texts[index] = section.Text
	}
	return strings.Join(texts, "\n\n")
}

const skillsIntro = "Skills are instructions for particular kinds of work."

var instructionBlock = regexp.MustCompile(`(?s)<project_instructions path="([^"\n]*)">\n.*?\n</project_instructions>`)

// Parse finds the sections of a system prompt of which only the text was kept.
// Joined, they are that text again. What Pod Harness itself says comes out in
// larger pieces.
func Parse(text string) []Section {
	sections := []Section{}
	add := func(kind SectionKind, name, text string) {
		if text = strings.Trim(text, "\n"); text != "" {
			sections = append(sections, Section{Kind: kind, Name: name, Text: text})
		}
	}
	at := 0
	for _, block := range instructionBlock.FindAllStringSubmatchIndex(text, -1) {
		add(SectionBase, "", text[at:block[0]])
		add(SectionInstructions, text[block[2]:block[3]], text[block[0]:block[1]])
		at = block[1]
	}
	base, skills := text[at:], ""
	if found := strings.Index(base, skillsIntro); found >= 0 {
		base, skills = base[:found], base[found:]
	}
	add(SectionBase, "", base)
	add(SectionSkills, "", skills)
	if Join(sections) != text {
		return []Section{{Kind: SectionBase, Text: text}}
	}
	return sections
}

var folderLine = regexp.MustCompile(`(?m)^Working directory: (.+)$`)

func folderIn(sections []Section) string {
	for _, section := range sections {
		if found := folderLine.FindStringSubmatch(section.Text); section.Kind == SectionBase && found != nil {
			return found[1]
		}
	}
	return ""
}

// Changes says what differs between what a model was told and what holds now, each
// as a text for the model. It is empty when nothing does.
func Changes(told, now []Section) []string {
	changes, files := []string{}, []string{}
	skillsTold, skillsNow := "", ""
	for _, section := range now {
		switch section.Kind {
		case SectionBase:
			if !slices.ContainsFunc(told, func(known Section) bool {
				return known.Kind == SectionBase && strings.Contains(known.Text, section.Text)
			}) {
				changes = append(changes, section.Text)
			}
		case SectionInstructions:
			if !slices.Contains(told, section) {
				files = append(files, section.Text)
			}
		case SectionSkills:
			skillsNow = section.Text
		}
	}
	gone := []string{}
	for _, section := range told {
		switch section.Kind {
		case SectionInstructions:
			if !slices.ContainsFunc(now, func(other Section) bool { return other.Kind == section.Kind && other.Name == section.Name }) {
				gone = append(gone, "- "+section.Name)
			}
		case SectionSkills:
			skillsTold = section.Text
		}
	}
	if from, to := folderIn(told), folderIn(now); from != "" && to != "" && from != to {
		changes = append(changes, "The user moved this conversation to another folder, because the work belongs there. Relative paths now start from "+to+". What was said about the project so far may have been about "+from+", and what was changed there stays as it is.")
	}
	if len(gone) > 0 {
		changes = append(changes, "The instructions from these files do not apply any more:\n"+strings.Join(gone, "\n"))
	}
	if len(files) > 0 {
		changes = append(changes, "These AGENTS.md instructions are new, or replace the earlier ones from the same file. Where AGENTS.md files conflict, the one nearest to the working directory counts.\n\n"+strings.Join(files, "\n\n"))
	}
	switch {
	case skillsNow == skillsTold:
	case skillsNow == "":
		changes = append(changes, "The skills listed before are not available any more.")
	default:
		changes = append(changes, "This list of skills replaces any earlier one. "+skillsNow)
	}
	return changes
}

// Sections reads the instruction files as they are now.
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
		sections = append(sections, Section{Kind: SectionSkills, Text: skillsIntro + " When a description below matches the task, read that SKILL.md before you start and follow it. Relative paths in it start from its own directory.\n" + section})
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
