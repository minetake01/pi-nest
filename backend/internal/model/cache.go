package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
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
	// Only what Pod Harness reads of it, in the shape of models.dev.
	data, err := json.Marshal(catalog.providers)
	if err != nil {
		return fmt.Errorf("encode models.dev cache: %w", err)
	}
	if err := atomicfile.Write(path, data, atomicfile.Private); err != nil {
		return fmt.Errorf("write models.dev cache: %w", err)
	}
	return nil
}
