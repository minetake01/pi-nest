// Package program keeps an external program that is not part of Pod Harness: a person
// installs it when they want it, and brings it up to date when they want that.
// The version in use and the one before it stay on the disk.
package program

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
	"github.com/minetake01/pod-harness/backend/internal/fetch"
)

// Definition says what the program is and where its releases are.
type Definition struct {
	Name string
	// Repository is its place on GitHub.
	Repository string
	// Binary is the file that is started, without the ending Windows adds. Aliases
	// are the names some releases give it instead.
	Binary  string
	Aliases []string
	// Asset names the file of a version for a system; empty when there is none.
	Asset func(version, goos, goarch string) string
	// Newest names the tag to install by the notes of the newest stable release;
	// nil means that release itself.
	Newest func(notes string) string
}

type Program struct {
	Definition
	// API, GOOS and GOARCH are other ones only in tests.
	API, GOOS, GOARCH string
	dir               string
	client            *http.Client

	log func(string)

	// life ends with Close, and with it all that was started or is downloaded.
	life context.Context
	end  context.CancelFunc

	mu           sync.Mutex
	latest       string
	installation *Installation
	// problem is why the last installation failed.
	problem string
	running map[*Running]bool
	// changing is held while another version is taken.
	changing sync.Mutex
}

func Open(definition Definition, dir string, log func(string)) *Program {
	life, end := context.WithCancel(context.Background())
	return &Program{
		Definition: definition, API: "https://api.github.com", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		dir: dir, client: &http.Client{}, log: log, life: life, end: end, running: map[*Running]bool{},
	}
}

// Close stops every version that was started here.
func (p *Program) Close() {
	p.end()
	p.mu.Lock()
	running := slices.Collect(maps.Keys(p.running))
	p.mu.Unlock()
	for _, one := range running {
		one.Stop()
	}
}

// state is what is remembered in state.json.
type state struct {
	Version  string `json:"version"`
	Previous string `json:"previous,omitempty"`
}

func (p *Program) statePath() string { return filepath.Join(p.dir, "state.json") }

func (p *Program) load() (state, error) {
	var saved state
	raw, err := os.ReadFile(p.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return saved, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	if err != nil {
		err = fmt.Errorf("%s の状態を読めません: %w", p.Name, err)
	}
	return saved, err
}

func (p *Program) versions() string { return filepath.Join(p.dir, "versions") }

func (p *Program) file(name string) string {
	if p.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// Path is where the program of that version is.
func (p *Program) Path(version string) string {
	return filepath.Join(p.versions(), version, p.file(p.Binary))
}

func (p *Program) has(version string) bool {
	info, err := os.Stat(p.Path(version))
	return version != "" && err == nil && info.Mode().IsRegular()
}

// Version is the one in use, empty while there is none.
func (p *Program) Version() string {
	if saved, err := p.load(); err == nil && p.has(saved.Version) {
		return saved.Version
	}
	return ""
}

// Supported says whether there can be a version for this system.
func (p *Program) Supported() bool { return p.Asset("", p.GOOS, p.GOARCH) != "" }

type Status struct {
	Supported bool `json:"supported"`
	// Version is empty while none is installed, and Latest until it was checked.
	Version         string `json:"version"`
	Latest          string `json:"latest"`
	UpdateAvailable bool   `json:"update_available"`
	// Installation is nil while none runs, and Problem why the last one failed.
	Installation *InstallationStatus `json:"installation"`
	Problem      string              `json:"problem"`
}

func (p *Program) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	version := p.Version()
	status := Status{
		Supported: p.Supported(), Version: version, Latest: p.latest,
		UpdateAvailable: version != "" && p.latest != "" && p.latest != version,
		Problem:         p.problem,
	}
	if current := p.installation; current != nil {
		status.Installation = &InstallationStatus{Item: current.item, Done: current.done, Total: current.total}
	}
	return status
}

// Release is a version that can be installed on this system.
type Release struct {
	Version string
	// Size is that of the download.
	Size              int64
	name, url, digest string
}

type published struct {
	Tag    string `json:"tag_name"`
	Notes  string `json:"body"`
	Assets []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func (p *Program) published(ctx context.Context, which string) (published, error) {
	var found published
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	failed := func(err error) (published, error) {
		return found, fmt.Errorf("%s の最新バージョンを確認できません: %w", p.Name, err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.API+"/repos/"+p.Repository+"/releases/"+which, nil)
	if err != nil {
		return failed(err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := p.client.Do(request)
	if err != nil {
		return failed(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return failed(fmt.Errorf("HTTP %d", response.StatusCode))
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&found); err != nil {
		return failed(err)
	}
	return found, nil
}

// Check asks for the newest release.
func (p *Program) Check(ctx context.Context) (Release, error) {
	if !p.Supported() {
		return Release{}, fmt.Errorf("%s には %s/%s 用のバージョンがありません", p.Name, p.GOOS, p.GOARCH)
	}
	found, err := p.published(ctx, "latest")
	if err != nil {
		return Release{}, err
	}
	if p.Newest != nil {
		if tag := p.Newest(found.Notes); tag != found.Tag {
			if found, err = p.published(ctx, "tags/"+tag); err != nil {
				return Release{}, err
			}
		}
	}
	version := strings.TrimPrefix(found.Tag, "v")
	// It becomes the name of a folder.
	if version == "" || version == ".." || !filepath.IsLocal(version) || strings.ContainsAny(version, `/\`) {
		return Release{}, fmt.Errorf("%s の最新バージョンの名前 %q を読めません", p.Name, found.Tag)
	}
	p.mu.Lock()
	p.latest = version
	p.mu.Unlock()
	name := p.Asset(version, p.GOOS, p.GOARCH)
	for _, asset := range found.Assets {
		if asset.Name != name {
			continue
		}
		digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
		if !ok {
			return Release{}, fmt.Errorf("%s %s の %s には検証に使う値がありません", p.Name, version, name)
		}
		return Release{Version: version, Size: asset.Size, name: name, url: asset.URL, digest: digest}, nil
	}
	return Release{}, fmt.Errorf("%s %s に %s がありません", p.Name, version, name)
}

// CheckSoon looks for a newer version without being waited for. Only the check is
// automatic: installing stays a person's action.
func (p *Program) CheckSoon() {
	if p.Version() == "" {
		return
	}
	go func() {
		if _, err := p.Check(p.life); err != nil {
			p.log(err.Error())
		}
	}()
}

const stages = "stage-*"

// Get downloads a release, unless it is here. got is told how much there is.
func (p *Program) Get(ctx context.Context, release Release, got func(int64)) error {
	if p.has(release.Version) {
		return nil
	}
	archive := filepath.Join(p.downloads(), release.name)
	if err := fetch.File(ctx, p.client, release.url, archive, release.digest, got); err != nil {
		return err
	}
	// Left by attempts that did not finish.
	left, _ := filepath.Glob(filepath.Join(p.dir, stages))
	for _, stage := range left {
		_ = os.RemoveAll(stage)
	}
	stage, err := os.MkdirTemp(p.dir, stages)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := fetch.Unpack(archive, stage); err != nil {
		return fmt.Errorf("%s を展開できません: %w", p.Name, err)
	}
	found, err := p.find(stage)
	if err != nil {
		return err
	}
	home, target := filepath.Dir(found), filepath.Dir(p.Path(release.Version))
	if err := os.Rename(found, filepath.Join(home, p.file(p.Binary))); err != nil {
		return err
	}
	if err := os.MkdirAll(p.versions(), 0o700); err != nil {
		return err
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	if err := os.Rename(home, target); err != nil {
		return err
	}
	return os.RemoveAll(p.downloads())
}

func (p *Program) downloads() string { return filepath.Join(p.dir, "downloads") }

func (p *Program) find(root string) (string, error) {
	found := ""
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		for _, name := range append([]string{p.Binary}, p.Aliases...) {
			if strings.EqualFold(entry.Name(), p.file(name)) {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err == nil && found == "" {
		err = fmt.Errorf("%s の配布物に %s がありません", p.Name, p.file(p.Binary))
	}
	return found, err
}

// Use goes over to a version once try has shown that it works. The one before
// stays in use when it does not. Older ones go.
func (p *Program) Use(version string, try func() error) error {
	p.changing.Lock()
	defer p.changing.Unlock()
	saved, err := p.load()
	if err != nil {
		return err
	}
	if saved.Version == version {
		return nil
	}
	if !p.has(saved.Version) {
		saved.Version = ""
	}
	if err := try(); err != nil {
		_ = os.RemoveAll(filepath.Dir(p.Path(version)))
		if saved.Version != "" {
			return fmt.Errorf("%s %s が起動しないため、%s を使い続けます: %w", p.Name, version, saved.Version, err)
		}
		return fmt.Errorf("%s %s が起動しません: %w", p.Name, version, err)
	}
	if err := atomicfile.WriteJSON(p.statePath(), state{Version: version, Previous: saved.Version}); err != nil {
		return err
	}
	entries, err := os.ReadDir(p.versions())
	for _, entry := range entries {
		if name := entry.Name(); name != version && name != saved.Version {
			_ = os.RemoveAll(filepath.Join(p.versions(), name))
		}
	}
	return err
}

// Run starts the version in use. When it does not work, the one before is taken
// back, if that does.
func (p *Program) Run(start func(version string) error) error {
	saved, err := p.load()
	if err != nil {
		return err
	}
	if !p.has(saved.Version) {
		return fmt.Errorf("%s はインストールされていません", p.Name)
	}
	err = start(saved.Version)
	if err == nil || !p.has(saved.Previous) || start(saved.Previous) != nil {
		return err
	}
	p.changing.Lock()
	defer p.changing.Unlock()
	return atomicfile.WriteJSON(p.statePath(), state{Version: saved.Previous})
}
