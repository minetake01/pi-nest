package epoch

import (
	"os"
	"path/filepath"
	"testing"
)

func next(t *testing.T, dir string) uint64 {
	t.Helper()
	counter, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	epoch, err := counter.Next()
	if err != nil {
		t.Fatal(err)
	}
	return epoch
}

func TestTheNumbersGoOnAfterARestart(t *testing.T) {
	dir := t.TempDir()
	if first, second := next(t, dir), next(t, dir); first != 2 || second != 3 {
		t.Fatalf("epochs = %d, %d; want 2, 3", first, second)
	}
}

func TestADamagedFileStartsOver(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "node-identity.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if first, second := next(t, dir), next(t, dir); first != 2 || second != 3 {
		t.Fatalf("epochs = %d, %d; want 2, 3", first, second)
	}
}
