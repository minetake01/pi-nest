package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

type EditTool struct{}

func (EditTool) Name() string { return "edit" }

func (EditTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        "edit",
		Description: "Edit a single file using exact text replacement. Every edits[].oldText must match a unique, non-overlapping region of the original file. Read the file before editing it.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Path to the file to edit (relative or absolute)"},
    "edits": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "oldText": {"type": "string", "description": "Exact text for one targeted replacement"},
          "newText": {"type": "string", "description": "Replacement text for this targeted edit"}
        },
        "required": ["oldText", "newText"]
      },
      "description": "One or more targeted replacements matched against the original file"
    }
  },
  "required": ["path", "edits"],
  "additionalProperties": false
}`),
	}
}

type editReplacement struct {
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}

type editArgs struct {
	Path    string            `json:"path"`
	Edits   []editReplacement `json:"edits"`
	OldText *string           `json:"oldText"`
	NewText *string           `json:"newText"`
}

type matchRange struct {
	start int
	end   int
	edit  editReplacement
}

func (EditTool) Execute(_ context.Context, raw json.RawMessage, env *Environment) (Result, error) {
	var args editArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Text: fmt.Sprintf("Invalid edit arguments: %v", err), IsError: true}, nil
	}
	if len(args.Edits) == 0 && args.OldText != nil && args.NewText != nil {
		args.Edits = []editReplacement{{OldText: *args.OldText, NewText: *args.NewText}}
	}
	if len(args.Edits) == 0 {
		return Result{Text: "Edit tool input is invalid. edits must contain at least one replacement.", IsError: true}, nil
	}
	path, err := resolvePath(env.Cwd, args.Path)
	if err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return Result{Text: fmt.Sprintf("Could not edit file: %s. %v", args.Path, err), IsError: true}, nil
	}
	if err := env.ReadState.Check(path, current, "editing"); err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}

	original := string(current)
	bom := ""
	if strings.HasPrefix(original, "\uFEFF") {
		bom = "\uFEFF"
		original = strings.TrimPrefix(original, "\uFEFF")
	}
	normalized := normalizeLineEndings(original)
	ranges := make([]matchRange, 0, len(args.Edits))
	for _, edit := range args.Edits {
		oldText := normalizeLineEndings(edit.OldText)
		if oldText == "" {
			return Result{Text: "Edit tool input is invalid. oldText must not be empty.", IsError: true}, nil
		}
		count := strings.Count(normalized, oldText)
		if count == 0 {
			return Result{Text: fmt.Sprintf("Could not find oldText in %s. Read the file again and provide exact text.", args.Path), IsError: true}, nil
		}
		if count > 1 {
			return Result{Text: fmt.Sprintf("oldText matched %d times in %s. Provide a unique match with more surrounding context.", count, args.Path), IsError: true}, nil
		}
		start := strings.Index(normalized, oldText)
		end := start + len(oldText)
		for _, existing := range ranges {
			if start < existing.end && existing.start < end {
				return Result{Text: fmt.Sprintf("Edits overlap in %s. Merge overlapping changes into one edit.", args.Path), IsError: true}, nil
			}
		}
		ranges = append(ranges, matchRange{start: start, end: end, edit: edit})
	}
	sortRangesByStart(ranges)
	result := normalized
	for index := len(ranges) - 1; index >= 0; index-- {
		change := ranges[index]
		result = result[:change.start] + change.edit.NewText + result[change.end:]
	}
	if strings.Contains(original, "\r\n") {
		result = strings.ReplaceAll(result, "\n", "\r\n")
	}
	result = bom + result
	if err := writeFileAtomic(path, []byte(result)); err != nil {
		return Result{Text: fmt.Sprintf("Could not edit file: %s. %v", args.Path, err), IsError: true}, nil
	}
	if env.ReadState == nil {
		env.ReadState = NewReadState()
	}
	env.ReadState.MarkRead(path, []byte(result))
	return Result{Text: fmt.Sprintf("Successfully replaced %d block(s) in %s.", len(ranges), args.Path)}, nil
}

func normalizeLineEndings(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

func sortRangesByStart(ranges []matchRange) {
	for i := 1; i < len(ranges); i++ {
		for j := i; j > 0 && ranges[j].start < ranges[j-1].start; j-- {
			ranges[j], ranges[j-1] = ranges[j-1], ranges[j]
		}
	}
}
