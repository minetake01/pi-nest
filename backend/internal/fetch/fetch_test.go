package fetch

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func digestOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func TestAnInterruptedDownloadGoesOnWhereItStopped(t *testing.T) {
	const content = "0123456789"
	ranges := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(content))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "models", "a.gguf")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".part", []byte(content[:4]), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := File(context.Background(), server.Client(), server.URL, path, digestOf(content), nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != content || ranges[0] != "bytes=4-" {
		t.Fatalf("file = %q after ranges %q", data, ranges)
	}
}

func TestAFileWithAnotherChecksumIsNotKept(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("other")) }))
	defer server.Close()
	folder := t.TempDir()
	err := File(context.Background(), server.Client(), server.URL, filepath.Join(folder, "a"), digestOf("wanted"), nil)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("error = %v", err)
	}
	if left, _ := os.ReadDir(folder); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestNothingInAnArchiveLandsOutside(t *testing.T) {
	for _, header := range []tar.Header{
		{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o600},
		{Name: "lib.so", Typeflag: tar.TypeSymlink, Linkname: "../../evil"},
	} {
		folder := t.TempDir()
		archive := filepath.Join(folder, "a.tar.gz")
		file, err := os.Create(archive)
		if err != nil {
			t.Fatal(err)
		}
		packed := gzip.NewWriter(file)
		writer := tar.NewWriter(packed)
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		_ = writer.Close()
		_ = packed.Close()
		_ = file.Close()
		if err := Unpack(archive, filepath.Join(folder, "out")); err == nil {
			t.Errorf("unpacked %s -> %s", header.Name, header.Linkname)
		}
	}
}
