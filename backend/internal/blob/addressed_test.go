package blob

import (
	"context"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/digest"
)

func TestAnAddressedObjectIsWrittenOnceAndRepairedWhenDamaged(t *testing.T) {
	ctx := context.Background()
	for _, packed := range []bool{false, true} {
		store, err := NewLocal(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		objects := Addressed{Store: store, Prefix: "objects/", ContentType: "application/zip", Packed: packed}
		data := []byte("content")
		name := digest.Of(data)
		if _, err := objects.Put(ctx, digest.Of([]byte("other")), data); err == nil {
			t.Fatal("stored under the digest of something else")
		}
		for _, existed := range []bool{false, true} {
			if got, err := objects.Put(ctx, name, data); err != nil || got != existed {
				t.Fatalf("existed = %v, %v, want %v", got, err, existed)
			}
		}
		if _, err := store.Put(ctx, "objects/"+name, []byte("damaged"), "application/zip"); err != nil {
			t.Fatal(err)
		}
		if _, err := objects.Get(ctx, name); err == nil {
			t.Fatal("read a damaged object")
		}
		if existed, err := objects.Put(ctx, name, data); err != nil || existed {
			t.Fatalf("a damaged object counts as there: %v, %v", existed, err)
		}
		if got, err := objects.Get(ctx, name); err != nil || string(got) != "content" {
			t.Fatalf("read %q, %v", got, err)
		}
	}
}
