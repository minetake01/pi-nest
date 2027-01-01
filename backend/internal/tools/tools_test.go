package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

func testEnvironment(t *testing.T) *Environment {
	t.Helper()
	return &Environment{Cwd: t.TempDir(), ReadState: NewReadState()}
}

func executeTool(t *testing.T, tool Tool, env *Environment, args string) Result {
	t.Helper()
	result, err := tool.Execute(context.Background(), json.RawMessage(args), env)
	if err != nil {
		t.Fatalf("%s Execute: %v", tool.Name(), err)
	}
	return result
}

func TestWriteRequiresReadingExistingFileFirst(t *testing.T) {
	env := testEnvironment(t)
	path := filepath.Join(env.Cwd, "a.txt")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}

	result := executeTool(t, WriteTool{}, env, `{"path":"a.txt","content":"changed"}`)
	if !result.IsError || !strings.Contains(result.Text, "Read it first") {
		t.Fatalf("unread write result = %+v", result)
	}
	content, _ := os.ReadFile(path)
	if string(content) != "original" {
		t.Fatalf("unread write changed file to %q", content)
	}

	read := executeTool(t, ReadTool{}, env, `{"path":"a.txt"}`)
	if read.IsError || read.Text != "original" {
		t.Fatalf("read result = %+v", read)
	}
	result = executeTool(t, WriteTool{}, env, `{"path":"a.txt","content":"changed"}`)
	if result.IsError {
		t.Fatalf("write result = %+v", result)
	}
	content, _ = os.ReadFile(path)
	if string(content) != "changed" {
		t.Fatalf("write content = %q", content)
	}
}

func TestWriteCreatesNewFileAndParents(t *testing.T) {
	env := testEnvironment(t)
	result := executeTool(t, WriteTool{}, env, `{"path":"nested/new.txt","content":"new"}`)
	if result.IsError {
		t.Fatalf("write result = %+v", result)
	}
	content, err := os.ReadFile(filepath.Join(env.Cwd, "nested", "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "new" {
		t.Fatalf("content = %q", content)
	}
}

func TestWriteRequiresRereadAfterExternalChange(t *testing.T) {
	env := testEnvironment(t)
	path := filepath.Join(env.Cwd, "a.txt")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := executeTool(t, ReadTool{}, env, `{"path":"a.txt"}`); result.IsError {
		t.Fatalf("read result = %+v", result)
	}
	if err := os.WriteFile(path, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := executeTool(t, WriteTool{}, env, `{"path":"a.txt","content":"third"}`)
	if !result.IsError || !strings.Contains(result.Text, "changed since it was last read") {
		t.Fatalf("changed write result = %+v", result)
	}
	if result := executeTool(t, ReadTool{}, env, `{"path":"a.txt"}`); result.IsError {
		t.Fatalf("re-read result = %+v", result)
	}
	if result := executeTool(t, WriteTool{}, env, `{"path":"a.txt","content":"third"}`); result.IsError {
		t.Fatalf("write after re-read result = %+v", result)
	}
}

func TestReadOffsetAndLimit(t *testing.T) {
	env := testEnvironment(t)
	if err := os.WriteFile(filepath.Join(env.Cwd, "lines.txt"), []byte("one\ntwo\nthree\nfour\nfive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := executeTool(t, ReadTool{}, env, `{"path":"lines.txt","offset":2,"limit":2}`)
	if result.IsError {
		t.Fatalf("read result = %+v", result)
	}
	if !strings.HasPrefix(result.Text, "two\nthree") || !strings.Contains(result.Text, "2 more lines") {
		t.Fatalf("read text = %q", result.Text)
	}
}

func TestReadContinuesWithoutLosingTextAtTheByteLimit(t *testing.T) {
	env := testEnvironment(t)
	line := strings.Repeat("x", 999)
	content := strings.Repeat(line+"\n", 60)
	if err := os.WriteFile(filepath.Join(env.Cwd, "long.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	result := executeTool(t, ReadTool{}, env, `{"path":"long.txt"}`)
	shown, note, _ := strings.Cut(result.Text, "\n\n[")
	if shown != strings.TrimSuffix(strings.Repeat(line+"\n", 51), "\n") || !strings.Contains(note, "lines 1-51 of 60. Use offset=52") {
		t.Fatalf("shown = %d bytes, note = %q", len(shown), note)
	}

	if err := os.WriteFile(filepath.Join(env.Cwd, "one.txt"), []byte(strings.Repeat("x", 60*1024)+"\nnext\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result = executeTool(t, ReadTool{}, env, `{"path":"one.txt"}`)
	if !strings.Contains(result.Text, "Line 1 of 2 is longer than 50KB") || !strings.Contains(result.Text, "offset=2") {
		t.Fatalf("note = %q", result.Text[len(result.Text)-200:])
	}
}

func TestEditRequiresReadAndPreservesBOMAndCRLF(t *testing.T) {
	env := testEnvironment(t)
	path := filepath.Join(env.Cwd, "a.txt")
	original := "\uFEFFline one\r\nline two\r\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	result := executeTool(t, EditTool{}, env, `{"path":"a.txt","edits":[{"oldText":"line two","newText":"changed"}]}`)
	if !result.IsError || !strings.Contains(result.Text, "Read it first") {
		t.Fatalf("unread edit result = %+v", result)
	}
	if result := executeTool(t, ReadTool{}, env, `{"path":"a.txt"}`); result.IsError {
		t.Fatalf("read result = %+v", result)
	}
	result = executeTool(t, EditTool{}, env, `{"path":"a.txt","edits":[{"oldText":"line two","newText":"changed"}]}`)
	if result.IsError {
		t.Fatalf("edit result = %+v", result)
	}
	content, _ := os.ReadFile(path)
	if string(content) != "\uFEFFline one\r\nchanged\r\n" {
		t.Fatalf("edited content = %q", content)
	}
	result = executeTool(t, EditTool{}, env, `{"path":"a.txt","edits":[{"oldText":"changed","newText":"a\r\nb"}]}`)
	content, _ = os.ReadFile(path)
	if result.IsError || string(content) != "\uFEFFline one\r\na\r\nb\r\n" {
		t.Fatalf("edited content = %q, result = %+v", content, result)
	}
}

func TestEditRejectsAmbiguousOrOverlappingMatches(t *testing.T) {
	env := testEnvironment(t)
	if err := os.WriteFile(filepath.Join(env.Cwd, "a.txt"), []byte("same\nsame\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := executeTool(t, ReadTool{}, env, `{"path":"a.txt"}`); result.IsError {
		t.Fatalf("read result = %+v", result)
	}
	result := executeTool(t, EditTool{}, env, `{"path":"a.txt","edits":[{"oldText":"same","newText":"x"}]}`)
	if !result.IsError || !strings.Contains(result.Text, "matched 2 times") {
		t.Fatalf("ambiguous result = %+v", result)
	}
	result = executeTool(t, EditTool{}, env, `{"path":"a.txt","edits":[{"oldText":"same\nsame","newText":"same\nsame"}]}`)
	if !result.IsError || !strings.Contains(result.Text, "No edit was applied") {
		t.Fatalf("result without a change = %+v", result)
	}
	if err := os.WriteFile(filepath.Join(env.Cwd, "b.txt"), []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := executeTool(t, ReadTool{}, env, `{"path":"b.txt"}`); result.IsError {
		t.Fatalf("read b result = %+v", result)
	}
	result = executeTool(t, EditTool{}, env, `{"path":"b.txt","edits":[{"oldText":"abc","newText":"x"},{"oldText":"bcd","newText":"y"}]}`)
	if !result.IsError || !strings.Contains(result.Text, "overlap") {
		t.Fatalf("overlap result = %+v", result)
	}
}

func TestRegistryExecutesKnownAndUnknownTools(t *testing.T) {
	env := testEnvironment(t)
	registry := NewRegistry(ReadTool{}, WriteTool{}, EditTool{})
	if got := len(registry.Definitions()); got != 3 {
		t.Fatalf("definitions = %d", got)
	}
	result, err := registry.Execute(context.Background(), model.ToolCall{
		ID:        "call-1",
		Name:      "missing",
		Arguments: json.RawMessage(`{}`),
	}, env)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(result.Text, "Unknown tool") || !strings.Contains(result.Text, "read, write, edit") {
		t.Fatalf("unknown result = %+v", result)
	}
}
