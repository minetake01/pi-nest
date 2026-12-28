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

	"github.com/minetake01/pi-nest/backend/internal/hubclient"
)

type GitInfo struct {
	Head   *string
	Branch *string
	Remote *string
}

// mapFile keeps at most one folder for each project.
type mapFile struct {
	Version int                 `json:"version"`
	Paths   map[string]mapEntry `json:"paths"`
}

type mapEntry struct {
	ProjectID string `json:"project_id"`
	LocalPath string `json:"local_path"`
}

// Projects is where the projects of all PCs are known.
type Projects interface {
	FindProjectByAlias(ctx context.Context, alias string) (*hubclient.Project, error)
	CreateProject(ctx context.Context, name string, aliases []string) (*hubclient.Project, error)
	ListProjects(ctx context.Context) ([]hubclient.Project, error)
}

type Resolver struct {
	client  Projects
	mapPath string
	mu      sync.Mutex
}

func NewResolver(client Projects, mapPath string) *Resolver {
	return &Resolver{client: client, mapPath: mapPath}
}

// Resolve finds the project a folder belongs to. The folder becomes the
// project's on this node only when the project has none yet, so one session
// started in another clone does not move where the next ones begin.
func (r *Resolver) Resolve(ctx context.Context, cwd string) (projectID *string, git GitInfo, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	git = readGitInfo(cwd)
	m, err := r.load()
	if err != nil {
		return nil, git, err
	}
	key := normalizeLocalPath(cwd)
	if mapped, ok := m.Paths[key]; ok {
		return &mapped.ProjectID, git, nil
	}
	id, err := r.identify(ctx, cwd, git)
	if err != nil {
		return nil, git, err
	}
	if m.keyOf(id) == "" {
		m.Paths[key] = mapEntry{ProjectID: id, LocalPath: cwd}
		if err := r.save(m); err != nil {
			return nil, git, err
		}
	}
	return &id, git, nil
}

// identify asks the Hub which project a folder is, by its Git remote, and
// creates the project when there is none to share.
func (r *Resolver) identify(ctx context.Context, cwd string, git GitInfo) (string, error) {
	if git.Remote != nil {
		if alias, ok := NormalizeGitRemote(*git.Remote); ok {
			return r.projectOfRemote(ctx, alias)
		}
	}
	name := filepath.Base(cwd)
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = "workspace"
	}
	created, err := r.client.CreateProject(ctx, name, nil)
	if err != nil {
		return "", err
	}
	return created.ProjectID, nil
}

func (r *Resolver) projectOfRemote(ctx context.Context, alias string) (string, error) {
	found, err := r.client.FindProjectByAlias(ctx, alias)
	if err != nil {
		return "", err
	}
	if found != nil {
		return found.ProjectID, nil
	}
	created, err := r.client.CreateProject(ctx, projectNameFromRemote(alias), []string{alias})
	if err == nil {
		return created.ProjectID, nil
	}
	// Another node may have created it since the lookup.
	var apiErr *hubclient.APIError
	if errors.As(err, &apiErr) && apiErr.Status == 409 {
		found, findErr := r.client.FindProjectByAlias(ctx, alias)
		if findErr == nil && found != nil {
			return found.ProjectID, nil
		}
	}
	return "", err
}

// SetFolder makes a folder the project's one place on this node.
func (r *Resolver) SetFolder(ctx context.Context, projectID, folder string) error {
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("%s is not an absolute path", folder)
	}
	folder = filepath.Clean(folder)
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a folder on this node", folder)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := r.load()
	if err != nil {
		return err
	}
	key := normalizeLocalPath(folder)
	if owner, ok := m.Paths[key]; ok && owner.ProjectID != projectID {
		return fmt.Errorf("%s is already the folder of project %s; remove it there first", folder, r.projectName(ctx, owner.ProjectID))
	}
	delete(m.Paths, m.keyOf(projectID))
	m.Paths[key] = mapEntry{ProjectID: projectID, LocalPath: folder}
	return r.save(m)
}

func (r *Resolver) ClearFolder(projectID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := r.load()
	if err != nil {
		return err
	}
	key := m.keyOf(projectID)
	if key == "" {
		return fmt.Errorf("project %s has no folder on this node", projectID)
	}
	delete(m.Paths, key)
	return r.save(m)
}

// projectName serves an error message, so the id stands in when the Hub
// cannot say.
func (r *Resolver) projectName(ctx context.Context, projectID string) string {
	projects, err := r.client.ListProjects(ctx)
	if err == nil {
		for _, project := range projects {
			if project.ProjectID == projectID {
				return project.Name
			}
		}
	}
	return projectID
}

func (m *mapFile) keyOf(projectID string) string {
	for key, entry := range m.Paths {
		if entry.ProjectID == projectID {
			return key
		}
	}
	return ""
}

// Folder is where the project's sessions begin on this node.
func (r *Resolver) Folder(projectID string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, err := r.load()
	if err != nil {
		return "", err
	}
	key := m.keyOf(projectID)
	if key == "" {
		return "", fmt.Errorf("project %s has no folder on this node", projectID)
	}
	return m.Paths[key].LocalPath, nil
}

func (r *Resolver) Known() ([]mapEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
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
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse project map %s: %w", r.mapPath, err)
	}
	if m.Paths == nil {
		return nil, fmt.Errorf("project map %s has no paths", r.mapPath)
	}
	return &m, nil
}

func (r *Resolver) save(m *mapFile) error {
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
