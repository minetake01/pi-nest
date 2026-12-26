package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const ModelsDevURL = "https://models.dev/api.json"

// catalogAge is how old a local copy may be before models.dev is asked again:
// models appear and prices change.
const catalogAge = 24 * time.Hour

// LoadCatalogWithCache fetches models.dev when there is no recent local copy.
// An older copy still serves while models.dev cannot be reached. The cache is
// written atomically so an interrupted fetch cannot replace a working catalog.
func LoadCatalogWithCache(ctx context.Context, cachePath, url string, client *http.Client) (*Catalog, error) {
	var cached *Catalog
	if cachePath != "" {
		if catalog, err := LoadCatalogFile(cachePath); err == nil {
			cached = catalog
			if info, err := os.Stat(cachePath); err == nil && time.Since(info.ModTime()) < catalogAge {
				return cached, nil
			}
		}
	}
	if url == "" {
		return nil, fmt.Errorf("models.dev catalog URL is empty")
	}
	catalog, err := FetchCatalog(ctx, url, client)
	if err != nil {
		if cached != nil {
			return cached, nil
		}
		return nil, err
	}
	if cachePath != "" {
		if err := saveCatalog(cachePath, catalog); err != nil {
			return nil, err
		}
	}
	return catalog, nil
}

func saveCatalog(path string, catalog *Catalog) error {
	// The catalog is a map of raw provider data; fetch/parse already proved it
	// valid. Keep the exact models.dev shape in a small, stable cache envelope.
	// Re-marshaling the typed subset would drop fields the next parse ignores
	// but that future versions may need, so write the provider map directly.
	providers := make(map[string]any, len(catalog.providers))
	for providerID, provider := range catalog.providers {
		providers[providerID] = provider
	}
	data, err := json.Marshal(providers)
	if err != nil {
		return fmt.Errorf("encode models.dev cache: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create models.dev cache directory: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "models.dev-*.tmp")
	if err != nil {
		return fmt.Errorf("create models.dev cache: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace models.dev cache: %w", err)
	}
	return nil
}
