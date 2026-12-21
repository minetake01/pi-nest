package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/minetake01/pi-nest/node-go/internal/hub"
)

type GitInfo struct {
	Head   *string
	Branch *string
	Remote *string
}

type mapFile struct {
	Version int                 `json:"version"`
	Paths   map[string]mapEntry `json:"paths"`
}

type mapEntry struct {
	ProjectID string `json:"project_id"`
	LocalPath string `json:"local_path"`
}

type Resolver struct {
	client  *hub.Client
	mapPath string
	mu      sync.Mutex
}

func NewResolver(client *hub.Client, mapPath string) *Resolver {
	return &Resolver{client: client, mapPath: mapPath}
}

func (r *Resolver) Resolve(ctx context.Context, cwd string) (projectID *string, git GitInfo, err error) {
	git = readGitInfo(cwd)
	m, err := r.load()
	if err != nil {
		return nil, git, err
	}
	key := normalizeLocalPath(cwd)
	if mapped, ok := m.Paths[key]; ok && mapped.ProjectID != "" {
		id := mapped.ProjectID
		return &id, git, nil
	}
	if git.Remote == nil {
		name := filepath.Base(cwd)
		if name == "." || name == string(filepath.Separator) || name == "" {
			name = "workspace"
		}
		created, err := r.client.CreateProject(ctx, name, nil)
		if err != nil {
			return nil, git, err
		}
		m.Paths[key] = mapEntry{ProjectID: created.ProjectID, LocalPath: cwd}
		if err := r.save(m); err != nil {
			return nil, git, err
		}
		return &created.ProjectID, git, nil
	}
	alias, ok := NormalizeGitRemote(*git.Remote)
	if !ok {
		name := filepath.Base(cwd)
		created, err := r.client.CreateProject(ctx, name, nil)
		if err != nil {
			return nil, git, err
		}
		m.Paths[key] = mapEntry{ProjectID: created.ProjectID, LocalPath: cwd}
		if err := r.save(m); err != nil {
			return nil, git, err
		}
		return &created.ProjectID, git, nil
	}
	found, err := r.client.FindProjectByAlias(ctx, alias)
	if err != nil {
		return nil, git, err
	}
	if found != nil {
		m.Paths[key] = mapEntry{ProjectID: found.ProjectID, LocalPath: cwd}
		if err := r.save(m); err != nil {
			return nil, git, err
		}
		return &found.ProjectID, git, nil
	}
	name := projectNameFromRemote(alias)
	created, err := r.client.CreateProject(ctx, name, []string{alias})
	if err != nil {
		var apiErr *hub.APIError
		if errors.As(err, &apiErr) && apiErr.Status == 409 {
			found, findErr := r.client.FindProjectByAlias(ctx, alias)
			if findErr == nil && found != nil {
				m.Paths[key] = mapEntry{ProjectID: found.ProjectID, LocalPath: cwd}
				if saveErr := r.save(m); saveErr != nil {
					return nil, git, saveErr
				}
				return &found.ProjectID, git, nil
			}
		}
		return nil, git, err
	}
	m.Paths[key] = mapEntry{ProjectID: created.ProjectID, LocalPath: cwd}
	if err := r.save(m); err != nil {
		return nil, git, err
	}
	return &created.ProjectID, git, nil
}

func (r *Resolver) Known(ctx context.Context) ([]mapEntry, error) {
	m, err := r.load()
	if err != nil {
		return nil, err
	}
	result := make([]mapEntry, 0, len(m.Paths))
	for _, entry := range m.Paths {
		result = append(result, entry)
	}
	return result, nil
}

func (r *Resolver) load() (*mapFile, error) {
	raw, err := os.ReadFile(r.mapPath)
	if errors.Is(err, os.ErrNotExist) {
		return &mapFile{Version: 1, Paths: map[string]mapEntry{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read project map: %w", err)
	}
	var m mapFile
	if err := json.Unmarshal(raw, &m); err != nil || m.Paths == nil {
		return &mapFile{Version: 1, Paths: map[string]mapEntry{}}, nil
	}
	return &m, nil
}

func (r *Resolver) save(m *mapFile) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(r.mapPath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(r.mapPath), "projects-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, r.mapPath)
}

func normalizeLocalPath(value string) string {
	value = strings.ReplaceAll(value, "\\", "/")
	value = strings.TrimRight(value, "/")
	if runtime.GOOS == "windows" {
		return strings.ToLower(value)
	}
	return value
}

func readGitInfo(cwd string) GitInfo {
	top := gitOutput(cwd, "rev-parse", "--show-toplevel")
	if top == nil {
		return GitInfo{}
	}
	return GitInfo{
		Head:   gitOutput(*top, "rev-parse", "HEAD"),
		Branch: gitOutput(*top, "symbolic-ref", "--short", "HEAD"),
		Remote: gitOutput(*top, "remote", "get-url", "origin"),
	}
}

func InspectGit(cwd string) GitInfo {
	return readGitInfo(cwd)
}

func gitOutput(cwd string, args ...string) *string {
	ctx, cancel := context.WithTimeout(context.Background(), 10e9)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return nil
	}
	return &value
}

// NormalizeGitRemote mirrors the Hub's canonical alias: https://host/path with
// lowercase host and path, no .git suffix, and default ports removed.
func NormalizeGitRemote(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || strings.Contains(value, "\\") {
		return "", false
	}
	if len(value) >= 2 && value[1] == ':' && ((value[0] >= 'a' && value[0] <= 'z') || (value[0] >= 'A' && value[0] <= 'Z')) {
		return "", false
	}
	var host, pathPart, port, scheme string
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Hostname() == "" {
			return "", false
		}
		scheme = strings.ToLower(parsed.Scheme)
		switch scheme {
		case "http", "https", "ssh", "git", "git+ssh", "ssh+git":
		default:
			return "", false
		}
		host = parsed.Hostname()
		port = parsed.Port()
		pathPart = parsed.Path
	} else {
		idx := strings.Index(value, ":")
		if idx <= 0 {
			return "", false
		}
		host = value[:idx]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		pathPart = value[idx+1:]
		scheme = "ssh"
	}
	pathPart = strings.Trim(pathPart, "/")
	pathPart = strings.TrimSuffix(pathPart, ".git")
	pathPart = strings.TrimSuffix(pathPart, ".git")
	if pathPart == "" || strings.Contains(pathPart, "..") {
		return "", false
	}
	defaultPort := map[string]string{"http": "80", "https": "443", "ssh": "22", "git": "9418", "git+ssh": "22", "ssh+git": "22"}[scheme]
	authority := strings.ToLower(host)
	if port != "" && port != defaultPort {
		authority += ":" + port
	}
	return "https://" + authority + "/" + strings.ToLower(pathPart), true
}

func projectNameFromRemote(alias string) string {
	parsed, err := url.Parse(alias)
	if err != nil {
		return "project"
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) == 0 || parts[len(parts)-1] == "" {
		return "project"
	}
	return parts[len(parts)-1]
}
