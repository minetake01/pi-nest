package snapshot

import (
	"context"
	"errors"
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

func TestEveryStoredSnapshotIsToldAndMustBeTaken(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	told := []Digest{}
	store.OnStored(func(_ context.Context, digest Digest) error {
		told = append(told, digest)
		return nil
	})
	for range 2 {
		// The second time also: the first may not have got to the Hub.
		if _, err := store.Put([]byte("hello")); err != nil {
			t.Fatal(err)
		}
	}
	if want := DigestOf([]byte("hello")); len(told) != 2 || told[0] != want || told[1] != want {
		t.Fatalf("told of %v", told)
	}
	store.OnStored(func(context.Context, Digest) error { return errors.New("disk full") })
	if _, err := store.Put([]byte("other")); err == nil {
		t.Fatal("Put succeeded although nobody will bring the snapshot to the Hub")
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
	path := filepath.Join(dir, string(digest[:2]), string(digest)+".zst")
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(digest); err == nil {
		t.Fatal("Get accepted tampered snapshot")
	}
	if _, err := store.Put([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if data, err := store.Get(digest); err != nil || string(data) != "hello" {
		t.Fatalf("after storing it again: %q, %v", data, err)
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
