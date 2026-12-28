package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/definitions"
	"github.com/minetake01/pi-nest/backend/internal/domain"
)

const (
	definitionsKey           = "definitions/signed.json"
	definitionsArchivePrefix = "definitions/archives/"
)

// definitionStore keeps the skills and MCP servers every node gets, as a GUI
// signed them. Edits are serialized so that none is lost.
type definitionStore struct {
	blobs blob.Store
	mu    sync.Mutex
}

func (s *definitionStore) read(ctx context.Context) (definitions.Bundle, error) {
	var bundle definitions.Bundle
	metadata, err := s.blobs.Head(ctx, definitionsKey)
	if err != nil || metadata == nil {
		return bundle, err
	}
	object, err := s.blobs.Get(ctx, definitionsKey)
	if err != nil {
		return bundle, err
	}
	if err := json.Unmarshal(object.Data, &bundle); err != nil {
		return bundle, fmt.Errorf("parse stored definitions: %w", err)
	}
	return bundle, nil
}

func (h *Hub) getDefinitions(c *call) error {
	bundle, err := h.definitions.read(c.Context())
	if err != nil {
		return err
	}
	return c.send(200, bundle)
}

// putDefinitions takes the next manifest and the items the Hub does not have.
func (h *Hub) putDefinitions(c *call) error {
	data, err := c.body(maxBodyBytes)
	if err != nil {
		return err
	}
	var update definitions.Bundle
	if err := json.Unmarshal(data, &update); err != nil {
		return domain.HTTPError(400, "invalid_json", "Request body is not valid JSON")
	}
	s := h.definitions
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.read(c.Context())
	if err != nil {
		return err
	}
	next, err := current.Apply(update, h.Devices.Registry())
	if err != nil {
		return domain.HTTPError(409, "definitions_conflict", err.Error())
	}
	manifest, err := next.Open(h.Devices.Registry())
	if err != nil {
		return domain.HTTPError(400, "invalid_definitions", err.Error())
	}
	archives, err := next.ArchiveDigests(manifest)
	if err != nil {
		return domain.HTTPError(400, "invalid_definitions", err.Error())
	}
	for _, digest := range archives {
		metadata, err := s.blobs.Head(c.Context(), definitionsArchivePrefix+digest)
		if err != nil {
			return err
		}
		if metadata == nil {
			return domain.HTTPError(400, "archive_missing", "定義のファイルが Hub にありません")
		}
	}
	if data, err = domain.Marshal(next); err != nil {
		return err
	}
	if _, err := s.blobs.Put(c.Context(), definitionsKey, data, "application/json; charset=utf-8"); err != nil {
		return err
	}
	h.relay.definitionsChanged()
	return c.send(200, next)
}

func (h *Hub) putDefinitionArchive(c *call) error {
	digest := c.PathValue("digest")
	if !definitions.IsArchiveDigest(digest) {
		return domain.HTTPError(400, "invalid_digest", "Archive digest is invalid")
	}
	data, err := c.body(definitions.MaxArchiveBytes)
	if err != nil {
		return err
	}
	if err := definitions.CheckArchive(data, digest); err != nil {
		return domain.HTTPError(400, "invalid_archive", err.Error())
	}
	key := definitionsArchivePrefix + digest
	existing, err := h.Blobs.Head(c.Context(), key)
	if err != nil {
		return err
	}
	if existing != nil {
		return c.send(200, map[string]any{"digest": digest, "existed": true})
	}
	if _, err := h.Blobs.Put(c.Context(), key, data, "application/zip"); err != nil {
		return err
	}
	return c.send(201, map[string]any{"digest": digest, "existed": false})
}

func (h *Hub) getDefinitionArchive(c *call) error {
	digest := c.PathValue("digest")
	if !definitions.IsArchiveDigest(digest) {
		return domain.HTTPError(400, "invalid_digest", "Archive digest is invalid")
	}
	object, err := h.Blobs.Get(c.Context(), definitionsArchivePrefix+digest)
	if err != nil {
		return err
	}
	header := c.w.Header()
	header.Set("Content-Type", "application/zip")
	header.Set("Content-Length", fmt.Sprintf("%d", len(object.Data)))
	_, _ = c.w.Write(object.Data)
	return nil
}
