package sidecar

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultRepo   = "router-for-me/CLIProxyAPI"
	maxAssetBytes = 256 << 20
)

type Release struct {
	Version string
	Assets  map[string]string
}

type Manager struct {
	Root    string
	Repo    string
	Client  *http.Client
	GOOS    string
	GOARCH  string
	APIBase string

	// startProcess and stopProcess are hooks so the update/rollback sequence
	// can be tested without launching a real CLIProxyAPI binary.
	startProcess func(context.Context, string) (*Process, error)
	stopProcess  func(*Process) error
}

func NewManager(root string) *Manager {
	if root == "" {
		root = filepath.Join("sidecar")
	}
	return &Manager{
		Root:   root,
		Repo:   DefaultRepo,
		Client: &http.Client{Timeout: 120 * time.Second},
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
	}
}

func (m *Manager) httpClient() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return http.DefaultClient
}

func (m *Manager) repo() string {
	if m.Repo != "" {
		return m.Repo
	}
	return DefaultRepo
}

// Latest reads the newest published CLIProxyAPI release.
func (m *Manager) Latest(ctx context.Context) (Release, error) {
	apiBase := m.APIBase
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	url := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, m.repo())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Release{}, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := m.httpClient().Do(request)
	if err != nil {
		return Release{}, fmt.Errorf("check CLIProxyAPI release: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("check CLIProxyAPI release: HTTP %d", response.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload); err != nil {
		return Release{}, fmt.Errorf("parse CLIProxyAPI release: %w", err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(payload.TagName), "v")
	if version == "" {
		return Release{}, fmt.Errorf("CLIProxyAPI release has no tag")
	}
	release := Release{Version: version, Assets: map[string]string{}}
	for _, asset := range payload.Assets {
		release.Assets[asset.Name] = asset.URL
	}
	return release, nil
}

func (m *Manager) assetName(version string) string {
	arch := m.GOARCH
	switch arch {
	case "arm64":
		arch = "aarch64"
	}
	extension := "tar.gz"
	if m.GOOS == "windows" {
		extension = "zip"
	}
	return fmt.Sprintf("CLIProxyAPI_%s_%s_%s.%s", version, m.GOOS, arch, extension)
}

func binaryName(goos string) string {
	if goos == "windows" {
		return "CLIProxyAPI.exe"
	}
	return "CLIProxyAPI"
}

// InstalledBinary returns the executable path for an installed version.
func (m *Manager) InstalledBinary(version string) string {
	return filepath.Join(m.Root, "versions", version, binaryName(m.GOOS))
}

func (m *Manager) Installed(version string) bool {
	info, err := os.Stat(m.InstalledBinary(version))
	return err == nil && !info.IsDir()
}

// Install downloads, verifies against the release checksums, extracts, and
// places one version. Existing versions are kept so an update can roll back.
func (m *Manager) Install(ctx context.Context, release Release) error {
	if m.Installed(release.Version) {
		return nil
	}
	assetName := m.assetName(release.Version)
	assetURL, ok := release.Assets[assetName]
	if !ok {
		return fmt.Errorf("CLIProxyAPI release %s has no asset %s", release.Version, assetName)
	}
	checksumURL, ok := release.Assets["checksums.txt"]
	if !ok {
		return fmt.Errorf("CLIProxyAPI release %s has no checksums.txt", release.Version)
	}
	expected, err := m.fetchChecksum(ctx, checksumURL, assetName)
	if err != nil {
		return err
	}
	data, err := m.download(ctx, assetURL)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), expected) {
		return fmt.Errorf("CLIProxyAPI %s checksum mismatch", release.Version)
	}

	stage, err := os.MkdirTemp(filepath.Join(m.Root), "install-*")
	if err != nil {
		return fmt.Errorf("create install staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return err
	}
	archivePath := filepath.Join(stage, assetName)
	if err := os.WriteFile(archivePath, data, 0o600); err != nil {
		return err
	}
	extracted := filepath.Join(stage, "extracted")
	if err := os.MkdirAll(extracted, 0o700); err != nil {
		return err
	}
	if m.GOOS == "windows" {
		if err := extractZip(archivePath, extracted); err != nil {
			return err
		}
	} else {
		if err := extractTarGz(archivePath, extracted); err != nil {
			return err
		}
	}
	binary, err := findBinary(extracted, m.GOOS)
	if err != nil {
		return err
	}
	// Upstream renamed the executable in 8.1.34; the manager always starts the
	// canonical name so installed versions stay uniform.
	canonical := filepath.Join(filepath.Dir(binary), binaryName(m.GOOS))
	if binary != canonical {
		if err := os.Rename(binary, canonical); err != nil {
			return fmt.Errorf("rename CLIProxyAPI binary: %w", err)
		}
		binary = canonical
	}
	versionDir := filepath.Join(m.Root, "versions", release.Version)
	if err := os.MkdirAll(filepath.Dir(versionDir), 0o700); err != nil {
		return err
	}
	if err := os.Rename(filepath.Dir(binary), versionDir); err != nil {
		return fmt.Errorf("install CLIProxyAPI %s: %w", release.Version, err)
	}
	if !m.Installed(release.Version) {
		return fmt.Errorf("CLIProxyAPI %s binary was not installed at the expected path", release.Version)
	}
	return nil
}

func (m *Manager) fetchChecksum(ctx context.Context, url, assetName string) (string, error) {
	data, err := m.download(ctx, url)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 2 {
			continue
		}
		if fields[1] == assetName || fields[1] == "*"+assetName {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", assetName)
}

func (m *Manager) download(ctx context.Context, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/octet-stream")
	response, err := m.httpClient().Do(request)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", url, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAssetBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if len(data) > maxAssetBytes {
		return nil, fmt.Errorf("download %s exceeds the size limit", url)
	}
	return data, nil
}

func extractZip(path, destination string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("open CLIProxyAPI archive: %w", err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		target, err := safeJoin(destination, file.Name)
		if err != nil {
			return err
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		if err := copyFile(source, target, file.Mode()); err != nil {
			_ = source.Close()
			return err
		}
		_ = source.Close()
	}
	return nil
}

func extractTarGz(path, destination string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("open CLIProxyAPI archive: %w", err)
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read CLIProxyAPI archive: %w", err)
		}
		target, err := safeJoin(destination, header.Name)
		if err != nil {
			return err
		}
		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		mode := os.FileMode(header.Mode) & 0o777
		if err := copyFile(reader, target, mode); err != nil {
			return err
		}
	}
}

func copyFile(source io.Reader, target string, mode os.FileMode) error {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, io.LimitReader(source, maxAssetBytes)); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func safeJoin(root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive entry escapes the install directory: %s", name)
	}
	target := filepath.Join(root, clean)
	relative, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "", fmt.Errorf("archive entry escapes the install directory: %s", name)
	}
	return target, nil
}

func findBinary(root, goos string) (string, error) {
	var found string
	candidates := []string{binaryName(goos)}
	if goos == "windows" {
		candidates = append(candidates, "cli-proxy-api.exe")
	} else {
		candidates = append(candidates, "cli-proxy-api")
	}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			for _, candidate := range candidates {
				if strings.EqualFold(info.Name(), candidate) {
					found = path
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("CLIProxyAPI archive did not contain %s", binaryName(goos))
	}
	return found, nil
}
