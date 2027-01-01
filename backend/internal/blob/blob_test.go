package blob

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

// fakeS3 keeps objects under their path-style URLs.
func fakeS3(t *testing.T) *S3 {
	t.Helper()
	var mu sync.Mutex
	objects := map[string][]byte{}
	types := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPut {
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			types[r.URL.Path] = r.Header.Get("Content-Type")
			return
		}
		data, ok := objects[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", types[r.URL.Path])
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("ETag", `"tag"`)
		w.Header().Set("Last-Modified", "Thu, 01 Jan 2026 00:00:00 GMT")
		if r.Method == http.MethodGet {
			_, _ = w.Write(data)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ACCESS_KEY_ID", "key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	store, err := NewS3(context.Background(), S3Config{Bucket: "bucket", Region: "auto", Endpoint: server.URL, Prefix: "/pod-harness/", ForcePathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for path := range objects {
			if path != "/bucket/pod-harness/a/b.json" {
				t.Errorf("unexpected object %s", path)
			}
		}
	})
	return store
}

func TestBothStoresKeepObjectsAndRefuseUnsafeKeys(t *testing.T) {
	local, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]Store{"local": local, "s3": fakeS3(t)} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if metadata, err := store.Head(ctx, "a/b.json"); metadata != nil || err != nil {
				t.Fatalf("head of a missing object = %v, %v", metadata, err)
			}
			var failure *domain.Error
			if _, err := store.Get(ctx, "a/b.json"); !errors.As(err, &failure) || failure.Code != "blob_not_found" {
				t.Fatalf("get of a missing object = %v", err)
			}
			for _, content := range []string{"first", "second"} {
				if _, err := store.Put(ctx, "a/b.json", []byte(content), "application/json"); err != nil {
					t.Fatal(err)
				}
				object, err := store.Get(ctx, "a/b.json")
				if err != nil || string(object.Data) != content || *object.ContentType != "application/json" || object.Size != int64(len(content)) {
					t.Fatalf("object = %+v, %v", object, err)
				}
			}
			for _, key := range []string{"", "/a", "a/", "a//b", "../a", "a/../b", `a\b`, "a\x00b", ".pi-nest-metadata/x"} {
				if _, err := store.Put(ctx, key, []byte("x"), "text/plain"); !errors.As(err, &failure) || failure.Code != "invalid_blob_key" {
					t.Errorf("%q = %v", key, err)
				}
			}
		})
	}
}
