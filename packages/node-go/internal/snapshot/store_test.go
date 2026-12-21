package snapshot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPutIsContentAddressedAndReadable(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	first, err := store.Put([]byte("hello"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	second, err := store.Put([]byte("hello"))
	if err != nil {
		t.Fatalf("second Put: %v", err)
	}
	if first != second {
		t.Fatalf("digests differ: %q %q", first, second)
	}
	data, err := store.Get(first)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("data = %q", data)
	}
	if !store.Has(first) {
		t.Fatal("Has returned false")
	}
}

func TestGetRejectsTamperedSnapshot(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := store.Put([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, string(digest[:2]), string(digest))
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(digest); err == nil {
		t.Fatal("Get accepted tampered snapshot")
	}
	if _, err := store.Put([]byte("hello")); err == nil {
		t.Fatal("Put replaced a corrupt snapshot")
	}
}

func TestPutDifferentContentDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Put([]byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Put([]byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("different content has the same digest")
	}
	firstData, err := store.Get(first)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstData) != "first" {
		t.Fatalf("first snapshot = %q", firstData)
	}
}
