package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

const (
	defaultMaxReadLines = 2000
	defaultMaxReadBytes = 50 * 1024
)

type ReadTool struct{}

func (ReadTool) Name() string { return "read" }

// ConcurrencySafe is the tool's promise that reads may run side by side: a
// read changes nothing, not even the read record, which the store guards.
func (ReadTool) ConcurrencySafe(json.RawMessage) bool { return true }

func (ReadTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        "read",
		Description: "Read a text file or look at an image (PNG, JPEG, GIF, WebP) from the current working directory or an absolute path.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Path to the file to read (relative or absolute)"},
    "offset": {"type": "number", "description": "Line number to start reading from (1-indexed)"},
    "limit": {"type": "number", "description": "Maximum number of lines to read"}
  },
  "required": ["path"],
  "additionalProperties": false
}`),
	}
}

type readArgs struct {
	Path   string   `json:"path"`
	Offset *float64 `json:"offset"`
	Limit  *float64 `json:"limit"`
}

func (ReadTool) Execute(_ context.Context, raw json.RawMessage, env *Environment) (Result, error) {
	var args readArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Text: fmt.Sprintf("Invalid read arguments: %v", err), IsError: true}, nil
	}
	path, err := resolvePath(env.Cwd, args.Path)
	if err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return Result{Text: fmt.Sprintf("Could not read file: %s. %v", args.Path, err), IsError: true}, nil
	}
	if info.IsDir() {
		return Result{Text: fmt.Sprintf("Could not read file: %s is a directory", args.Path), IsError: true}, nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Result{Text: fmt.Sprintf("Could not read file: %s. %v", args.Path, err), IsError: true}, nil
	}
	if mimeType := imageType(content); mimeType != "" {
		image, note, err := imageForModel(content, mimeType)
		if err != nil {
			return Result{Text: fmt.Sprintf("Could not read image: %s. %v", args.Path, err), IsError: true}, nil
		}
		image.Name = args.Path
		if env.ReadState == nil {
			env.ReadState = NewReadState()
		}
		env.ReadState.MarkRead(path, content)
		return Result{Text: note, Images: []model.Image{image}}, nil
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return Result{Text: fmt.Sprintf("Could not read file: %s appears to be binary", args.Path), IsError: true}, nil
	}
	if !utf8.Valid(content) {
		return Result{Text: fmt.Sprintf("Could not read file: %s is not valid UTF-8 text", args.Path), IsError: true}, nil
	}
	if env.ReadState == nil {
		env.ReadState = NewReadState()
	}

	offset := 1
	if args.Offset != nil {
		value := int(*args.Offset)
		if float64(value) != *args.Offset || value < 1 {
			return Result{Text: "Offset must be a positive integer (1-indexed)", IsError: true}, nil
		}
		offset = value
	}
	limit := 0
	if args.Limit != nil {
		value := int(*args.Limit)
		if float64(value) != *args.Limit || value < 0 {
			return Result{Text: "Limit must be a non-negative integer", IsError: true}, nil
		}
		limit = value
	}
	text := string(content)
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	totalLines := len(lines)
	if len(lines) == 0 {
		env.ReadState.MarkRead(path, content)
		return Result{Text: ""}, nil
	}
	if offset > totalLines {
		return Result{Text: fmt.Sprintf("Offset %d is beyond end of file (%d lines total)", offset, totalLines), IsError: true}, nil
	}
	env.ReadState.MarkRead(path, content)
	end := totalLines
	if limit > 0 && offset-1+limit < end {
		end = offset - 1 + limit
	}
	selected := strings.Join(lines[offset-1:end], "\n")

	output, truncated, shownLines := truncateRead(selected)
	if truncated {
		endLine := offset + shownLines - 1
		nextOffset := endLine + 1
		if end < totalLines {
			return Result{Text: fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", output, offset, endLine, totalLines, nextOffset)}, nil
		}
		return Result{Text: fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", output, offset, endLine, totalLines, nextOffset)}, nil
	}
	if end < totalLines {
		return Result{Text: fmt.Sprintf("%s\n\n[%d more lines in file. Use offset=%d to continue.]", output, totalLines-end, end+1)}, nil
	}
	return Result{Text: output}, nil
}

func truncateRead(text string) (string, bool, int) {
	lines := strings.Split(text, "\n")
	shown := len(lines)
	if shown > defaultMaxReadLines {
		shown = defaultMaxReadLines
		text = strings.Join(lines[:shown], "\n")
	}
	if len(text) > defaultMaxReadBytes {
		text = text[:defaultMaxReadBytes]
		shown = strings.Count(text, "\n") + 1
		// Do not end on an invalid UTF-8 sequence introduced by the byte cut.
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		return text, true, shown
	}
	return text, shown < len(lines), shown
}
