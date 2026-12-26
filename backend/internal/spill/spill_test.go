package spill

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestASpillFileIsCreatedOnceAndMovedByAdopt(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "spills"))
	if err != nil {
		t.Fatal(err)
	}
	path, err := store.Spill("session-1", "read-output", []byte("the whole result"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.Base(path), "read-output") {
		t.Fatalf("the spill file lost its name: %s", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports the mode from the ACL, not from the POSIX bits the
	// store asks for; the directory's own ACL is what guards the file there.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("the spill file is readable as %v", info.Mode().Perm())
	}
	temp, err := store.TempFile("session-1", "shell")
	if err != nil {
		t.Fatal(err)
	}
	temp.WriteString("the output")
	temp.Close()
	moved, err := store.Adopt(temp.Name(), "session-1", "shell-output")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(moved) != filepath.Dir(path) {
		t.Fatalf("the adopted file landed in %s, want the session's spill directory", filepath.Dir(moved))
	}
}
