package guilink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/definitions"
	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/skillfetch"
	"github.com/minetake01/pod-harness/backend/internal/skills"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// The skills and MCP servers of all nodes are signed here. The Hub keeps them, and
// the nodes check who signed.

func (l *Link) readDefinitions(ctx context.Context, s *session, registry *trust.Registry) (definitions.Bundle, definitions.Manifest, error) {
	var bundle definitions.Bundle
	if err := s.client.JSON(ctx, http.MethodGet, "/api/definitions", nil, &bundle); err != nil {
		return bundle, definitions.Manifest{}, err
	}
	manifest, err := bundle.Open(registry)
	if err != nil {
		return bundle, manifest, err
	}
	return bundle, manifest, l.store.Accept(bundle.Seen(manifest))
}

func (l *Link) definitions(ctx context.Context, s *session) (any, error) {
	bundle, manifest, err := l.readDefinitions(ctx, s, l.store.Registry())
	if err != nil {
		return nil, err
	}
	skills, err := bundle.Skills(manifest)
	if err != nil {
		return nil, err
	}
	servers, err := bundle.Servers(manifest)
	return map[string]any{"skills": skills, "mcp_servers": servers}, err
}

func (l *Link) editDefinitions(ctx context.Context, s *session, registry *trust.Registry, edit func(definitions.Bundle, definitions.Manifest, *trust.Key) (*definitions.Bundle, error)) error {
	for attempt := 1; ; attempt++ {
		bundle, manifest, err := l.readDefinitions(ctx, s, registry)
		if err != nil {
			return err
		}
		update, err := edit(bundle, manifest, l.ownKey())
		if err != nil || update == nil {
			return err
		}
		err = s.client.JSON(ctx, http.MethodPut, "/api/definitions", update, nil)
		if !isConflict(err) || attempt == changeAttempts {
			return err
		}
	}
}

func inspectFolder(path string) (any, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("フォルダが選ばれていません")
	}
	files, err := definitions.InspectFolder(path)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, file := range files {
		total += file.Size
	}
	return map[string]any{"name": filepath.Base(filepath.Clean(path)), "files": files, "total": total}, nil
}

// fetchedSkill is a skill on this PC that put_definition takes by its path.
type fetchedSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	// Command gets this skill alone again, Archive tells whether it changed.
	Command string `json:"command"`
	Archive string `json:"archive"`
}

// fetchSkills gets what a skills command names. The files stay until the next
// call, so that the person can choose among them.
func (l *Link) fetchSkills(ctx context.Context, command string) (any, error) {
	request, err := skillfetch.Parse(command)
	if err != nil {
		return nil, err
	}
	folder, err := os.MkdirTemp("", "pod-harness-skills-")
	if err != nil {
		return nil, err
	}
	l.keepFetched(folder)
	found, err := skillfetch.Fetch(ctx, request, folder)
	if err != nil {
		return nil, err
	}
	result := make([]fetchedSkill, 0, len(found))
	for _, skill := range found {
		data, _, err := definitions.PackFolder(skill.Dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", skill.Name, err)
		}
		result = append(result, fetchedSkill{
			ID: filepath.Base(skill.Dir), Name: skill.Name, Description: skill.Description, Path: skill.Dir,
			Command: request.Only(skill.Name), Archive: digest.Of(data),
		})
	}
	return map[string]any{"skills": result, "named": len(request.Skills) > 0}, nil
}

// keepFetched removes the folder of the last fetch, and remembers the next one.
func (l *Link) keepFetched(folder string) {
	l.mu.Lock()
	last := l.fetched
	l.fetched = folder
	l.mu.Unlock()
	if last != "" {
		_ = os.RemoveAll(last)
	}
}

func (l *Link) prepareDefinition(ctx context.Context, s *session, kind, id string, value json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return nil, fmt.Errorf("定義を読めません: %w", err)
	}
	rawFolder, ok := fields["folder_path"]
	if !ok {
		return value, nil
	}
	var folder string
	if err := json.Unmarshal(rawFolder, &folder); err != nil {
		return nil, fmt.Errorf("フォルダの場所を読めません: %w", err)
	}
	delete(fields, "folder_path")
	folder = strings.TrimSpace(folder)
	if folder == "" {
		return nil, errors.New("フォルダが選ばれていません")
	}
	if kind == definitions.KindSkill {
		var source string
		_ = json.Unmarshal(fields["source"], &source)
		if source == "folder" {
			skill, err := skills.Load(folder)
			if err != nil {
				return nil, err
			}
			if fields["name"], err = json.Marshal(skill.Name); err != nil {
				return nil, err
			}
			if fields["description"], err = json.Marshal(skill.Description); err != nil {
				return nil, err
			}
		}
	}
	data, files, err := definitions.PackFolder(folder)
	if err != nil {
		return nil, err
	}
	if len(data) > 0 {
		name := digest.Of(data)
		if err := s.atHub().PutDefinitionArchive(ctx, name, data); err != nil {
			return nil, err
		}
		if fields["archive"], err = json.Marshal(name); err != nil {
			return nil, err
		}
		if fields["files"], err = json.Marshal(files); err != nil {
			return nil, err
		}
	} else {
		delete(fields, "archive")
		fields["files"] = json.RawMessage("[]")
	}
	return json.Marshal(fields)
}

func (l *Link) putDefinition(ctx context.Context, s *session, kind, id string, value json.RawMessage) error {
	prepared, err := l.prepareDefinition(ctx, s, kind, id, value)
	if err != nil {
		return err
	}
	return l.editDefinitions(ctx, s, l.store.Registry(), func(bundle definitions.Bundle, manifest definitions.Manifest, key *trust.Key) (*definitions.Bundle, error) {
		update, err := bundle.Put(key, manifest, kind, id, prepared)
		return &update, err
	})
}

func (l *Link) deleteDefinition(ctx context.Context, s *session, kind, id string) error {
	return l.editDefinitions(ctx, s, l.store.Registry(), func(_ definitions.Bundle, manifest definitions.Manifest, key *trust.Key) (*definitions.Bundle, error) {
		update, err := manifest.Delete(key, kind, id)
		return &update, err
	})
}
