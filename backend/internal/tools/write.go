package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

type WriteTool struct{}

func (WriteTool) Name() string { return "write" }

func (WriteTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        "write",
		Description: "Write content to a file. Creates the file if it doesn't exist, overwrites if it does. Automatically creates parent directories. Read an existing file before writing it.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Path to the file to write (relative or absolute)"},
    "content": {"type": "string", "description": "Content to write to the file"}
  },
  "required": ["path", "content"],
  "additionalProperties": false
}`),
	}
}

type writeArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (WriteTool) Execute(_ context.Context, raw json.RawMessage, env *Environment) (Result, error) {
	var args writeArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Text: fmt.Sprintf("Invalid write arguments: %v", err), IsError: true}, nil
	}
	path, err := resolvePath(env.Cwd, args.Path)
	if err != nil {
		return Result{Text: err.Error(), IsError: true}, nil
	}
	exists, err := fileExists(path)
	if err != nil {
		return Result{Text: fmt.Sprintf("Could not write file: %s. %v", args.Path, err), IsError: true}, nil
	}
	if exists {
		current, err := os.ReadFile(path)
		if err != nil {
			return Result{Text: fmt.Sprintf("Could not write file: %s. %v", args.Path, err), IsError: true}, nil
		}
		if err := env.ReadState.Check(path, current, "writing"); err != nil {
			return Result{Text: err.Error(), IsError: true}, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Result{Text: fmt.Sprintf("Could not create parent directory for %s. %v", args.Path, err), IsError: true}, nil
	}
	if err := writeFileAtomic(path, []byte(args.Content)); err != nil {
		return Result{Text: fmt.Sprintf("Could not write file: %s. %v", args.Path, err), IsError: true}, nil
	}
	if env.ReadState == nil {
		env.ReadState = NewReadState()
	}
	env.ReadState.MarkRead(path, []byte(args.Content))
	return Result{Text: fmt.Sprintf("Successfully wrote to %s", args.Path)}, nil
}

func writeFileAtomic(path string, content []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".pinest-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(mode); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}
