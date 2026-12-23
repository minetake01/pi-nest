package definitions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/mcptools"
)

const ManifestVersion = 1

type File struct {
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64"`
	SHA256        string `json:"sha256"`
}

type Skill struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	Source         string  `json:"source"`
	InstallCommand *string `json:"install_command"`
	Files          []File  `json:"files"`
	UpdatedAt      string  `json:"updated_at"`
	Version        int     `json:"version"`
}

type McpServer struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Command   []string          `json:"command"`
	Env       map[string]string `json:"env"`
	URL       *string           `json:"url"`
	Headers   map[string]string `json:"headers"`
	Files     []File            `json:"files"`
	UpdatedAt string            `json:"updated_at"`
	Version   int               `json:"version"`
}

type Manifest struct {
	Version    int         `json:"version"`
	UpdatedAt  string      `json:"updated_at"`
	Skills     []Skill     `json:"skills"`
	MCPServers []McpServer `json:"mcp_servers"`
}

// Apply mirrors the Hub's definitions into the node state directory. Skills go
// under skills/<id> (the same layout the skill loader reads), and MCP servers
// become mcp-servers.json for the next connection pass. A failed skill or
// command is logged and skipped so one bad definition does not block the rest.
func Apply(ctx context.Context, data []byte, stateDir string, logger func(string)) error {
	if logger == nil {
		logger = func(string) {}
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("parse Hub definitions: %w", err)
	}
	if manifest.Version != ManifestVersion {
		return fmt.Errorf("unsupported Hub definitions version %d", manifest.Version)
	}
	skillsRoot := filepath.Join(stateDir, "skills")
	if err := os.MkdirAll(skillsRoot, 0o700); err != nil {
		return err
	}
	wanted := map[string]bool{}
	for _, skill := range manifest.Skills {
		wanted[skill.ID] = true
	}
	if entries, err := os.ReadDir(skillsRoot); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && !wanted[entry.Name()] {
				_ = os.RemoveAll(filepath.Join(skillsRoot, entry.Name()))
			}
		}
	}
	for _, skill := range manifest.Skills {
		if err := applySkill(ctx, skill, stateDir, logger); err != nil {
			logger(fmt.Sprintf("[node] skill %s skipped: %v", skill.ID, err))
		}
	}
	return applyMcpServers(manifest.MCPServers, stateDir, logger)
}

func applySkill(ctx context.Context, skill Skill, stateDir string, logger func(string)) error {
	target := filepath.Join(stateDir, "skills", skill.ID)
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	switch skill.Source {
	case "command":
		if skill.InstallCommand == nil || strings.TrimSpace(*skill.InstallCommand) == "" {
			return fmt.Errorf("install command is missing")
		}
		staging := filepath.Join(stateDir, "skills-install", skill.ID)
		if err := os.RemoveAll(staging); err != nil {
			return err
		}
		if err := os.MkdirAll(staging, 0o700); err != nil {
			return err
		}
		if err := writeFiles(staging, skill.Files); err != nil {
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
		return writeFiles(target, skill.Files)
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

func writeFiles(root string, files []File) error {
	for _, file := range files {
		target, err := safeJoin(root, file.Path)
		if err != nil {
			return err
		}
		data, err := base64.StdEncoding.DecodeString(file.ContentBase64)
		if err != nil {
			return fmt.Errorf("decode %s: %w", file.Path, err)
		}
		if file.SHA256 != "" {
			sum := sha256.Sum256(data)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), file.SHA256) {
				return fmt.Errorf("sha256 mismatch for %s", file.Path)
			}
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
		if !info.IsDir() && strings.EqualFold(info.Name(), "SKILL.md") {
			found = filepath.Dir(path)
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("install command did not produce a SKILL.md")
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

func applyMcpServers(servers []McpServer, stateDir string, logger func(string)) error {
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
		if err := writeFiles(dir, server.Files); err != nil {
			logger(fmt.Sprintf("[node] MCP server %s files: %v", server.ID, err))
			continue
		}
		config := mcptools.ServerConfig{
			Server:  server.ID,
			Env:     substitute(server.Env, dir),
			Headers: substitute(server.Headers, dir),
		}
		for _, argument := range server.Command {
			config.Command = append(config.Command, strings.ReplaceAll(argument, "${MCP_DIR}", dir))
		}
		if server.URL != nil {
			config.URL = strings.ReplaceAll(*server.URL, "${MCP_DIR}", dir)
		}
		configs = append(configs, config)
	}
	data, err := json.MarshalIndent(configs, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stateDir, "mcp-servers.json"), data, 0o600)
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
		return "", fmt.Errorf("definition file escapes its folder: %s", name)
	}
	target := filepath.Join(root, clean)
	relative, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "", fmt.Errorf("definition file escapes its folder: %s", name)
	}
	return target, nil
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
