package definitions

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/mcptools"
)

// File names one file of a definition; its content is in the archive.
type File struct {
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
}

type Skill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Source is always "folder": the files are in the archive.
	Source string `json:"source"`
	// InstallCommand is the skills command with which the GUI got the files and
	// can get them again. Nodes do not run it.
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
// only the definitions that changed. A failed skill is logged and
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
		if err := applySkill(ctx, skill, stateDir, cache); err != nil {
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

// writeFiles unpacks the files of a definition, which may have none.
func writeFiles(ctx context.Context, cache *archiveCache, archive, root string) error {
	if archive == "" {
		return nil
	}
	data, err := cache.get(ctx, archive)
	if err != nil {
		return err
	}
	return ExtractArchive(data, archive, root)
}

func applySkill(ctx context.Context, skill Skill, stateDir string, cache *archiveCache) error {
	target := filepath.Join(stateDir, "skills", skill.ID)
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	if err := writeFiles(ctx, cache, skill.Archive, target); err != nil {
		_ = os.RemoveAll(target)
		return err
	}
	return nil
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
		if err := writeFiles(ctx, cache, server.Archive, dir); err != nil {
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
