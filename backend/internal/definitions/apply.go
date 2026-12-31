package definitions

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/digest"
	"github.com/minetake01/pi-nest/backend/internal/mcptools"
	"github.com/minetake01/pi-nest/backend/internal/skills"
)

type File struct {
	Path          string  `json:"path"`
	Size          int64   `json:"size,omitempty"`
	ContentBase64 *string `json:"content_base64,omitempty"`
}

type Skill struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	Source         string  `json:"source"`
	InstallCommand *string `json:"install_command"`
	Archive        string  `json:"archive,omitempty"`
	Files          []File  `json:"files"`
	Version        int     `json:"version"`
}

type McpServer struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
	URL     *string           `json:"url"`
	Headers map[string]string `json:"headers"`
	Archive string            `json:"archive,omitempty"`
	Files   []File            `json:"files"`
	Version int               `json:"version"`
	// TimeoutSeconds is how long a call may go without a sign of life; zero is the
	// usual time.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Fetch downloads the archive of a definition from the Hub by its digest.
type Fetch func(ctx context.Context, digest string) ([]byte, error)

// Install mirrors definitions into the node state directory. The caller has
// checked who signed them. Skills go under skills/<id> (the same layout the
// skill loader reads), and MCP servers become mcp-servers.json for the next
// connection pass. Archives are cached by digest so that a change downloads
// only the definitions that changed. A failed skill or command is logged and
// skipped so one bad definition does not block the rest.
func Install(ctx context.Context, skills []Skill, servers []McpServer, stateDir string, fetch Fetch, logger func(string)) error {
	if logger == nil {
		logger = func(string) {}
	}
	for _, skill := range skills {
		if err := skill.check(); err != nil {
			return fmt.Errorf("skill %q: %w", skill.ID, err)
		}
	}
	for _, server := range servers {
		if err := server.check(); err != nil {
			return fmt.Errorf("MCP server %q: %w", server.ID, err)
		}
	}
	cache := &archiveCache{dir: filepath.Join(stateDir, "definitions-archives"), fetch: fetch}
	referenced := map[string]bool{}
	for _, skill := range skills {
		if skill.Archive != "" {
			referenced[skill.Archive] = true
		}
	}
	for _, server := range servers {
		if server.Archive != "" {
			referenced[server.Archive] = true
		}
	}
	defer cache.prune(referenced)
	skillsRoot := filepath.Join(stateDir, "skills")
	if err := os.MkdirAll(skillsRoot, 0o700); err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, skill := range skills {
		wanted[skill.ID] = true
	}
	if entries, err := os.ReadDir(skillsRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && !wanted[entry.Name()] {
				_ = os.RemoveAll(filepath.Join(skillsRoot, entry.Name()))
			}
		}
	}
	for _, skill := range skills {
		if err := applySkill(ctx, skill, stateDir, cache, logger); err != nil {
			logger(fmt.Sprintf("[node] skill %s skipped: %v", skill.ID, err))
		}
	}
	return applyMcpServers(ctx, servers, stateDir, cache, logger)
}

type archiveCache struct {
	dir   string
	fetch Fetch
}

func (c *archiveCache) get(ctx context.Context, name string) ([]byte, error) {
	if !digest.Valid(name) {
		return nil, fmt.Errorf("invalid archive digest %q", name)
	}
	path := filepath.Join(c.dir, name)
	if data, err := os.ReadFile(path); err == nil {
		if digest.Of(data) == name {
			return data, nil
		}
		_ = os.Remove(path)
	}
	if c.fetch == nil {
		return nil, fmt.Errorf("archive %s has not been downloaded", name)
	}
	data, err := c.fetch(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxArchiveBytes {
		return nil, fmt.Errorf("archive %s is too large", name)
	}
	if digest.Of(data) != name {
		return nil, fmt.Errorf("archive %s does not match its digest", name)
	}
	if err := os.MkdirAll(c.dir, 0o700); err == nil {
		_ = os.WriteFile(path, data, 0o600)
	}
	return data, nil
}

func (c *archiveCache) prune(wanted map[string]bool) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !wanted[entry.Name()] {
			_ = os.RemoveAll(filepath.Join(c.dir, entry.Name()))
		}
	}
}

func writeFiles(ctx context.Context, cache *archiveCache, archive string, files []File, root string) error {
	if archive != "" {
		data, err := cache.get(ctx, archive)
		if err != nil {
			return err
		}
		return ExtractArchive(data, archive, root)
	}
	return writeLegacyFiles(root, files)
}

func applySkill(ctx context.Context, skill Skill, stateDir string, cache *archiveCache, logger func(string)) error {
	target := filepath.Join(stateDir, "skills", skill.ID)
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	switch skill.Source {
	case "command":
		staging := filepath.Join(stateDir, "skills-install", skill.ID)
		if err := os.RemoveAll(staging); err != nil {
			return err
		}
		if err := os.MkdirAll(staging, 0o700); err != nil {
			return err
		}
		if err := writeFiles(ctx, cache, skill.Archive, skill.Files, staging); err != nil {
			return err
		}
		command, cancel := installCommand(ctx, *skill.InstallCommand, staging)
		output, err := command.CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("install command failed: %v: %s", err, truncate(string(output), 2000))
		}
		dir, err := findSkillDir(staging)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return copyDirectory(dir, target)
	default:
		if err := os.MkdirAll(target, 0o700); err != nil {
			return err
		}
		if err := writeFiles(ctx, cache, skill.Archive, skill.Files, target); err != nil {
			_ = os.RemoveAll(target)
			return err
		}
		return nil
	}
}

func installCommand(ctx context.Context, command, directory string) (*exec.Cmd, context.CancelFunc) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "pwsh", "-NoProfile", "-NonInteractive", "-Command", command)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", command)
	}
	cmd.Dir = directory
	cmd.Env = append(os.Environ(), "PINEST_SKILL_DIR="+directory)
	return cmd, cancel
}

func writeLegacyFiles(root string, files []File) error {
	for _, file := range files {
		target, err := safeJoin(root, file.Path)
		if err != nil {
			return err
		}
		if file.ContentBase64 == nil {
			return fmt.Errorf("%s のファイルの内容がありません", file.Path)
		}
		data, err := base64.StdEncoding.DecodeString(*file.ContentBase64)
		if err != nil {
			return fmt.Errorf("decode %s: %w", file.Path, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func findSkillDir(root string) (string, error) {
	found := ""
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && info.Name() == skills.FileName {
			found = filepath.Dir(path)
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("the install command did not produce a %s", skills.FileName)
	}
	return found, nil
}

func copyDirectory(source, target string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if info.IsDir() {
			return os.MkdirAll(destination, 0o700)
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		defer input.Close()
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			return err
		}
		output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode()|0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(output, input); err != nil {
			_ = output.Close()
			return err
		}
		return output.Close()
	})
}

func applyMcpServers(ctx context.Context, servers []McpServer, stateDir string, cache *archiveCache, logger func(string)) error {
	configs := make([]mcptools.ServerConfig, 0, len(servers))
	for _, server := range servers {
		dir := filepath.Join(stateDir, "mcp", server.ID)
		if err := os.RemoveAll(dir); err != nil {
			logger(fmt.Sprintf("[node] MCP server %s files: %v", server.ID, err))
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			logger(fmt.Sprintf("[node] MCP server %s files: %v", server.ID, err))
			continue
		}
		if err := writeFiles(ctx, cache, server.Archive, server.Files, dir); err != nil {
			logger(fmt.Sprintf("[node] MCP server %s files: %v", server.ID, err))
			_ = os.RemoveAll(dir)
			continue
		}
		config := mcptools.ServerConfig{
			Server:         server.ID,
			Env:            substitute(server.Env, dir),
			Headers:        substitute(server.Headers, dir),
			TimeoutSeconds: server.TimeoutSeconds,
		}
		for _, argument := range server.Command {
			config.Command = append(config.Command, strings.ReplaceAll(argument, "${MCP_DIR}", dir))
		}
		if server.URL != nil {
			config.URL = strings.ReplaceAll(*server.URL, "${MCP_DIR}", dir)
		}
		configs = append(configs, config)
	}
	return mcptools.SaveServers(stateDir, configs)
}

func substitute(values map[string]string, dir string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = strings.ReplaceAll(value, "${MCP_DIR}", dir)
	}
	return result
}

func safeJoin(root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("フォルダの外を指すファイルがあります: %s", name)
	}
	target := filepath.Join(root, clean)
	relative, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "", fmt.Errorf("フォルダの外を指すファイルがあります: %s", name)
	}
	return target, nil
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
