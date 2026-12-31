package inside

import (
	"path/filepath"
	"testing"
)

func TestNothingLeavesTheFolder(t *testing.T) {
	for _, name := range []string{"../a", "a/../../b", "/etc/passwd", "..", ""} {
		if path, err := Join("root", name); err == nil && path != "root" {
			t.Errorf("%q leads to %s", name, path)
		}
	}
	if path, err := Join("root", "a/b.txt"); err != nil || path != filepath.Join("root", "a", "b.txt") {
		t.Errorf("a/b.txt leads to %q, %v", path, err)
	}
}
