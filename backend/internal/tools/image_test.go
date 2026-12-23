package tools

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePNG(t *testing.T, path string, width, height int) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestReadShowsAnImageWithinWhatProvidersTake(t *testing.T) {
	env := testEnvironment(t)
	small := writePNG(t, filepath.Join(env.Cwd, "small.png"), 30, 20)
	result := executeTool(t, ReadTool{}, env, `{"path":"small.png"}`)
	if result.IsError || len(result.Images) != 1 || !bytes.Equal(result.Images[0].Data, small) {
		t.Fatalf("small image = %+v", result)
	}

	writePNG(t, filepath.Join(env.Cwd, "large.png"), 5000, 1000)
	result = executeTool(t, ReadTool{}, env, `{"path":"large.png"}`)
	if result.IsError || len(result.Images) != 1 {
		t.Fatalf("large image = %+v", result)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(result.Images[0].Data))
	if err != nil || config.Width != 2000 || config.Height != 400 {
		t.Fatalf("scaled to %dx%d, %v", config.Width, config.Height, err)
	}
	if !strings.Contains(result.Text, "5000x1000") || !strings.Contains(result.Text, "2000x400") {
		t.Fatalf("text = %q", result.Text)
	}

	if err := os.WriteFile(filepath.Join(env.Cwd, "broken.png"), small[:len(small)-20], 0o600); err != nil {
		t.Fatal(err)
	}
	if result = executeTool(t, ReadTool{}, env, `{"path":"broken.png"}`); !result.IsError || len(result.Images) != 0 {
		t.Fatalf("a broken image was accepted: %+v", result)
	}
}

func TestAnAnswerShowsOnlyLocalImageFiles(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "a b.png")
	writePNG(t, path, 2, 2)
	if err := os.WriteFile(filepath.Join(cwd, "secret.txt"), []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	slashed := filepath.ToSlash(path)
	for address, want := range map[string]bool{
		"a b.png": true, "a%20b.png": true, "./a b.png": true, slashed: true,
		"file:///" + strings.TrimPrefix(slashed, "/"): true,
		"missing.png": false, "secret.txt": false, "": false,
		"https://example.com/a.png": false, "//server/share/a.png": false, `\\server\share\a.png`: false,
		"file://server/share/a.png": false, "file://///server/share/a.png": false,
	} {
		image, ok := ImageFile(cwd, address)
		if ok != want || (ok && image.Name != address) {
			t.Errorf("%q = %v, %q", address, ok, image.Name)
		}
	}
}
