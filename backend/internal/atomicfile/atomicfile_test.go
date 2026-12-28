package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestWriteReplacesTheWholeFileAndLeavesNothingBeside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "settings.json")
	for _, content := range []string{"a longer first content", "second"} {
		if err := Write(path, []byte(content), Private); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Fatalf("content = %q, %v; want %q", got, err, content)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v; want only the file", entries, err)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != Private) {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
}

func TestWriteWaitsForAReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Write(path, []byte("old"), Private); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { _ = reader.Close() })
	if err := Write(path, []byte("new"), Private); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("content = %q", got)
	}
}

func TestAFailedWriteKeepsTheOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := WriteJSON(path, map[string]int{"version": 1}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if err := WriteJSON(path, func() {}); err == nil {
		t.Fatal("a value that is no JSON was written")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("content = %q, want %q", after, before)
	}
}
