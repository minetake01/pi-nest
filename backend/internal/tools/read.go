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
		Description: fmt.Sprintf("Read a UTF-8 text file, or look at an image (PNG, JPEG, GIF, WebP). One call returns at most %d lines or %dKB of text and says which offset continues.", defaultMaxReadLines, defaultMaxReadBytes/1024),
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Absolute, or relative to the working directory"},
    "offset": {"type": "number", "description": "Line to start from; the first line is 1"},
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
		return Result{Text: fmt.Sprintf("Could not read file: %s is a directory. List it with the shell.", args.Path), IsError: true}, nil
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
		return Result{Text: fmt.Sprintf("Could not read file: %s appears to be binary. This tool reads only UTF-8 text and images; inspect it with the shell.", args.Path), IsError: true}, nil
	}
	if !utf8.Valid(content) {
		return Result{Text: fmt.Sprintf("Could not read file: %s is not valid UTF-8 text. Read it with the shell in its own encoding.", args.Path), IsError: true}, nil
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
		return Result{Text: "[The file is empty.]"}, nil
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
		if shownLines == 0 {
			return Result{Text: fmt.Sprintf("%s\n\n[Line %d of %d is longer than %dKB and is cut here. Read the rest of it with the shell; offset=%d is the next line.]", output, offset, totalLines, defaultMaxReadBytes/1024, offset+1)}, nil
		}
		endLine := offset + shownLines - 1
		return Result{Text: fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", output, offset, endLine, totalLines, endLine+1)}, nil
	}
	if end < totalLines {
		return Result{Text: fmt.Sprintf("%s\n\n[%d more lines in file. Use offset=%d to continue.]", output, totalLines-end, end+1)}, nil
	}
	return Result{Text: output}, nil
}

// truncateRead cuts at the end of a line, so that the next offset skips
// nothing. It counts the complete lines it shows: 0 says that the first line
// alone is too long and is cut inside.
func truncateRead(text string) (string, bool, int) {
	lines := strings.Split(text, "\n")
	shown := len(lines)
	if shown > defaultMaxReadLines {
		shown = defaultMaxReadLines
		text = strings.Join(lines[:shown], "\n")
	}
	if len(text) > defaultMaxReadBytes {
		if end := strings.LastIndex(text[:defaultMaxReadBytes+1], "\n"); end >= 0 {
			text = text[:end]
			return text, true, strings.Count(text, "\n") + 1
		}
		text = text[:defaultMaxReadBytes]
		// Do not end on an invalid UTF-8 sequence introduced by the byte cut.
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		return text, true, 0
	}
	return text, shown < len(lines), shown
}
