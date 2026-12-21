package identity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEpochSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := store.Current(); got != 1 {
		t.Fatalf("Current = %d, want 1", got)
	}
	epoch, err := store.NextEpoch()
	if err != nil {
		t.Fatalf("NextEpoch: %v", err)
	}
	if epoch != 2 {
		t.Fatalf("NextEpoch = %d, want 2", epoch)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := reopened.Current(); got != 2 {
		t.Fatalf("reopened Current = %d, want 2", got)
	}
	epoch, err = reopened.NextEpoch()
	if err != nil {
		t.Fatalf("reopened NextEpoch: %v", err)
	}
	if epoch != 3 {
		t.Fatalf("reopened NextEpoch = %d, want 3", epoch)
	}
}

func TestCorruptEpochFileStartsFromInitialEpoch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "node-identity.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := store.Current(); got != 1 {
		t.Fatalf("Current = %d, want 1", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "node-identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved identityFile
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("identity was not repaired: %v", err)
	}
	if saved.Version != 1 || saved.Epoch != 1 {
		t.Fatalf("saved = %+v", saved)
	}
}
