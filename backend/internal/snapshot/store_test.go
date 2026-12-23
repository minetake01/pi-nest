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

func TestPutUploadsEverySnapshotAndFailsWhenUploadFails(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	uploads := 0
	var uploaded Digest
	store.SetUploader(func(_ context.Context, digest Digest, data []byte) error {
		uploads++
		uploaded = digest
		if string(data) != "hello" {
			t.Fatalf("uploaded = %q", data)
		}
		return nil
	})
	digest, err := store.Put([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if uploads != 1 || uploaded != digest {
		t.Fatalf("uploads = %d, uploaded = %q, digest = %q", uploads, uploaded, digest)
	}
	if _, err := store.Put([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if uploads != 2 {
		t.Fatalf("an existing snapshot was not offered to the uploader again: %d", uploads)
	}
	store.SetUploader(func(context.Context, Digest, []byte) error { return errors.New("offline") })
	if _, err := store.Put([]byte("other")); err == nil {
		t.Fatal("Put succeeded although the upload failed")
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
	path := filepath.Join(dir, string(digest[:2]), string(digest)+".gz")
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
