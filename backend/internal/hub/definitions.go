package hub

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/definitions"
	"github.com/minetake01/pi-nest/backend/internal/domain"
)

const (
	definitionsKey     = "definitions/index.json"
	maxDefinitionBytes = 4 << 20
)

// definitionStore keeps the skills and MCP servers every node gets, as one
// manifest. Edits are serialized so that none is lost.
type definitionStore struct {
	blobs blob.Store
	mu    sync.Mutex
}

func (s *definitionStore) read(ctx context.Context) (definitions.Manifest, error) {
	manifest := definitions.Manifest{
		Version: definitions.ManifestVersion, UpdatedAt: time.Unix(0, 0).UTC().Format("2006-01-02T15:04:05.000Z"),
		Skills: []definitions.Skill{}, MCPServers: []definitions.McpServer{},
	}
	metadata, err := s.blobs.Head(ctx, definitionsKey)
	if err != nil || metadata == nil {
		return manifest, err
	}
	object, err := s.blobs.Get(ctx, definitionsKey)
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(object.Data, &manifest); err != nil {
		return manifest, fmt.Errorf("parse stored definitions: %w", err)
	}
	if manifest.Version != definitions.ManifestVersion {
		return manifest, fmt.Errorf("stored definitions have unsupported version %d", manifest.Version)
	}
	return manifest, nil
}

func (s *definitionStore) change(ctx context.Context, edit func(*definitions.Manifest) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	manifest, err := s.read(ctx)
	if err != nil {
		return err
	}
	if err := edit(&manifest); err != nil {
		return err
	}
	manifest.UpdatedAt = domain.Now()
	data, err := domain.Marshal(manifest)
	if err != nil {
		return err
	}
	_, err = s.blobs.Put(ctx, definitionsKey, data, "application/json; charset=utf-8")
	return err
}

func (s *definitionStore) putSkill(ctx context.Context, skill definitions.Skill) (definitions.Skill, error) {
	err := s.change(ctx, func(manifest *definitions.Manifest) error {
		skill.Version = 1
		manifest.Skills = slices.DeleteFunc(manifest.Skills, func(old definitions.Skill) bool {
			if old.ID == skill.ID {
				skill.Version = old.Version + 1
			}
			return old.ID == skill.ID
		})
		manifest.Skills = append(manifest.Skills, skill)
		return nil
	})
	return skill, err
}

func (s *definitionStore) putServer(ctx context.Context, server definitions.McpServer) (definitions.McpServer, error) {
	err := s.change(ctx, func(manifest *definitions.Manifest) error {
		server.Version = 1
		manifest.MCPServers = slices.DeleteFunc(manifest.MCPServers, func(old definitions.McpServer) bool {
			if old.ID == server.ID {
				server.Version = old.Version + 1
			}
			return old.ID == server.ID
		})
		manifest.MCPServers = append(manifest.MCPServers, server)
		return nil
	})
	return server, err
}

func (s *definitionStore) deleteSkill(ctx context.Context, id string) error {
	return s.change(ctx, func(manifest *definitions.Manifest) error {
		count := len(manifest.Skills)
		manifest.Skills = slices.DeleteFunc(manifest.Skills, func(skill definitions.Skill) bool { return skill.ID == id })
		if len(manifest.Skills) == count {
			return domain.HTTPError(404, "not_found", fmt.Sprintf("Skill %s does not exist", id))
		}
		return nil
	})
}

func (s *definitionStore) deleteServer(ctx context.Context, id string) error {
	return s.change(ctx, func(manifest *definitions.Manifest) error {
		count := len(manifest.MCPServers)
		manifest.MCPServers = slices.DeleteFunc(manifest.MCPServers, func(server definitions.McpServer) bool { return server.ID == id })
		if len(manifest.MCPServers) == count {
			return domain.HTTPError(404, "not_found", fmt.Sprintf("MCP server %s does not exist", id))
		}
		return nil
	})
}

var definitionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func checkDefinitionID(c *domain.Check, id string) {
	if !definitionID.MatchString(id) {
		c.Fail("id", "id must be a short slug")
	}
}

func parseDefinitionFiles(c *domain.Check, value any) []definitions.File {
	files := []definitions.File{}
	if domain.IsMissing(value) {
		return files
	}
	for index, item := range c.Array(value, "files") {
		at := fmt.Sprintf("files[%d]", index)
		record := c.Object(item, at)
		path := strings.TrimLeft(strings.ReplaceAll(c.String(domain.Field(record, "path"), at+".path"), `\`, "/"), "/")
		for _, part := range strings.Split(path, "/") {
			if part == "" || part == "." || part == ".." {
				c.Fail(at+".path", "path must stay inside the definition folder")
			}
		}
		content := c.Verbatim(domain.Field(record, "content_base64"), at+".content_base64")
		data, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			c.Fail(at+".content_base64", "expected base64")
		}
		if len(data) > maxDefinitionBytes {
			c.Fail(at+".content_base64", "file exceeds the 4MB limit")
		}
		digest := sha256.Sum256(data)
		files = append(files, definitions.File{Path: path, ContentBase64: content, SHA256: hex.EncodeToString(digest[:])})
	}
	return files
}

func parseSkill(id string, body any) (definitions.Skill, error) {
	c := &domain.Check{}
	checkDefinitionID(c, id)
	record := c.Object(body, "skill")
	skill := definitions.Skill{
		ID: id, Source: "folder", UpdatedAt: domain.Now(),
		Name:  c.String(domain.Field(record, "name"), "name"),
		Files: parseDefinitionFiles(c, domain.Field(record, "files")),
	}
	skill.Description, _ = record["description"].(string)
	if command, ok := record["install_command"].(string); ok {
		skill.InstallCommand = &command
	}
	if record["source"] == "command" {
		skill.Source = "command"
		if skill.InstallCommand == nil {
			c.Fail("install_command", "a command-installed skill needs install_command")
		}
	}
	return skill, c.Err
}

func parseStringMap(c *domain.Check, value any, path string) map[string]string {
	result := map[string]string{}
	if domain.IsMissing(value) {
		return result
	}
	for key, item := range c.Object(value, path) {
		result[key] = c.Verbatim(item, path+"."+key)
	}
	return result
}

func parseMcpServer(id string, body any) (definitions.McpServer, error) {
	c := &domain.Check{}
	checkDefinitionID(c, id)
	record := c.Object(body, "mcp_server")
	server := definitions.McpServer{
		ID: id, Name: id, Command: []string{}, UpdatedAt: domain.Now(),
		Env:     parseStringMap(c, domain.Field(record, "env"), "env"),
		Headers: parseStringMap(c, domain.Field(record, "headers"), "headers"),
		Files:   parseDefinitionFiles(c, domain.Field(record, "files")),
	}
	if name, ok := record["name"].(string); ok && name != "" {
		server.Name = name
	}
	switch command := record["command"].(type) {
	case []any:
		for index, part := range command {
			server.Command = append(server.Command, c.Verbatim(part, fmt.Sprintf("command[%d]", index)))
		}
	case string:
		server.Command = strings.Fields(command)
	}
	if address, ok := record["url"].(string); ok && address != "" {
		server.URL = &address
	}
	if len(server.Command) == 0 && server.URL == nil {
		c.Fail("command", "an MCP server needs a command or URL")
	}
	return server, c.Err
}
