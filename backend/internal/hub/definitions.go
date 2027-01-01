package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/blob"
	"github.com/minetake01/pod-harness/backend/internal/definitions"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/record"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

const definitionsKey = "definitions/signed.json"

// definitionStore keeps the skills and MCP servers every node gets, as a GUI
// signed them. Edits are serialized so that none is lost.
type definitionStore struct {
	blobs blob.Store
	// archives are the files of the definitions.
	archives blob.Addressed
	mu       sync.Mutex
}

func newDefinitionStore(blobs blob.Store) *definitionStore {
	return &definitionStore{blobs: blobs, archives: blob.Addressed{Store: blobs, Prefix: "definitions/archives/", ContentType: "application/zip"}}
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

func (h *Hub) getDefinitions(c *serve.Call) error {
	bundle, err := h.definitions.read(c.Context())
	if err != nil {
		return err
	}
	return c.Send(200, bundle)
}

// putDefinitions takes the next manifest and the items the Hub does not have.
func (h *Hub) putDefinitions(c *serve.Call) error {
	var update definitions.Bundle
	if err := c.Into(&update, maxBodyBytes); err != nil {
		return err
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
	for _, name := range archives {
		stored, err := s.archives.Has(c.Context(), name)
		if err != nil {
			return err
		}
		if !stored {
			return domain.HTTPError(400, "archive_missing", "定義のファイルが Hub にありません")
		}
	}
	data, err := domain.Marshal(next)
	if err != nil {
		return err
	}
	if _, err := s.blobs.Put(c.Context(), definitionsKey, data, "application/json; charset=utf-8"); err != nil {
		return err
	}
	h.sockets.Notify(isNode, "definitions.changed", map[string]any{})
	return c.Send(200, next)
}

func (h *Hub) putDefinitionArchive(c *serve.Call) error {
	name, err := record.Digest(c)
	if err != nil {
		return err
	}
	data, err := c.Bytes(definitions.MaxArchiveBytes)
	if err != nil {
		return err
	}
	if err := definitions.CheckArchive(data, name); err != nil {
		return domain.HTTPError(400, "invalid_archive", err.Error())
	}
	existed, err := h.definitions.archives.Put(c.Context(), name, data)
	if err != nil {
		return err
	}
	return sendPut(c, name, existed)
}

func (h *Hub) getDefinitionArchive(c *serve.Call) error {
	name, err := record.Digest(c)
	if err != nil {
		return err
	}
	data, err := h.definitions.archives.Get(c.Context(), name)
	if err != nil {
		return err
	}
	return c.SendBytes("application/zip", data)
}
