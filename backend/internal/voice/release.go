package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/fetch"
)

const (
	repository = "ggml-org/llama.cpp"
	// testedBuild is installed when the stable release no longer says which
	// build it is.
	testedBuild = "b13368"
)

type asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type release struct {
	Tag    string  `json:"tag_name"`
	Body   string  `json:"body"`
	Assets []asset `json:"assets"`
}

// platforms name the build for each system. The Vulkan ones use the GPU of any
// maker, and the CPU where there is none.
var platforms = map[string]string{
	"windows/amd64": "win-vulkan-x64.zip",
	"windows/arm64": "win-vulkan-arm64.zip",
	"linux/amd64":   "ubuntu-vulkan-x64.tar.gz",
	"linux/arm64":   "ubuntu-vulkan-arm64.tar.gz",
	"darwin/arm64":  "macos-arm64.tar.gz",
}

var buildLink = regexp.MustCompile(`/releases/tag/(b\d+)`)

// latestBuild names the build of the newest stable release. That release has no
// files itself, and builds that are not stable appear several times a day.
func (l *Local) latestBuild(ctx context.Context) (string, error) {
	stable, err := l.release(ctx, "latest")
	if err != nil {
		return "", err
	}
	if link := buildLink.FindStringSubmatch(stable.Body); link != nil {
		return link[1], nil
	}
	return testedBuild, nil
}

func (l *Local) release(ctx context.Context, which string) (release, error) {
	var found release
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, l.api+"/repos/"+repository+"/releases/"+which, nil)
	if err != nil {
		return found, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := l.client.Do(request)
	if err != nil {
		return found, fmt.Errorf("check llama.cpp release: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return found, fmt.Errorf("check llama.cpp release: HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&found); err != nil {
		return found, fmt.Errorf("parse llama.cpp release: %w", err)
	}
	return found, nil
}

func (l *Local) assetOf(ctx context.Context, build string) (asset, error) {
	suffix, ok := platforms[l.platform]
	if !ok {
		return asset{}, fmt.Errorf("llama.cpp has no build for %s", l.platform)
	}
	found, err := l.release(ctx, "tags/"+build)
	if err != nil {
		return asset{}, err
	}
	for _, item := range found.Assets {
		if item.Name == "llama-"+build+"-bin-"+suffix {
			if !strings.HasPrefix(item.Digest, "sha256:") {
				return asset{}, fmt.Errorf("llama.cpp %s states no checksum for %s", build, item.Name)
			}
			return item, nil
		}
	}
	return asset{}, fmt.Errorf("llama.cpp %s has no file for %s", build, l.platform)
}

func (l *Local) binary(build string) string {
	name := "llama-server"
	if strings.HasPrefix(l.platform, "windows/") {
		name += ".exe"
	}
	return filepath.Join(l.dir, "versions", build, name)
}

// unpack puts a downloaded build where binary looks for it.
func (l *Local) unpack(archive, build string) error {
	stage, err := os.MkdirTemp(l.dir, "unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := fetch.Unpack(archive, stage); err != nil {
		return fmt.Errorf("unpack llama.cpp: %w", err)
	}
	target := l.binary(build)
	home := ""
	err = filepath.WalkDir(stage, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && entry.Name() == filepath.Base(target) {
			home = filepath.Dir(path)
			return filepath.SkipAll
		}
		return err
	})
	if err != nil {
		return err
	}
	if home == "" {
		return errors.New("the llama.cpp archive has no llama-server")
	}
	if err := os.MkdirAll(filepath.Join(l.dir, "versions"), 0o700); err != nil {
		return err
	}
	// Left by an attempt that did not finish.
	if err := os.RemoveAll(filepath.Dir(target)); err != nil {
		return err
	}
	return os.Rename(home, filepath.Dir(target))
}
