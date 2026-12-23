package model

import (
	"fmt"
	"sync"
)

// Registry resolves a model reference against models.dev plus explicitly
// supplied models. Manual entries are how custom endpoints and models absent
// from models.dev remain usable.
type Registry struct {
	mu      sync.RWMutex
	catalog *Catalog
	manual  map[string]Model
}

func NewRegistry(catalog *Catalog) *Registry {
	return &Registry{
		catalog: catalog,
		manual:  make(map[string]Model),
	}
}

func (r *Registry) AddManual(ref Reference, info ModelInfo) error {
	if err := ref.Validate(); err != nil {
		return err
	}
	if info.ID == "" {
		info.ID = ref.Model
	}
	if info.ID != ref.Model {
		return fmt.Errorf("manual model id %q does not match reference %q", info.ID, ref.Model)
	}
	if info.Name == "" {
		info.Name = info.ID
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.manual[ref.String()] = Model{Reference: ref, Info: info, Manual: true}
	return nil
}

func (r *Registry) Resolve(ref Reference) (Model, error) {
	if err := ref.Validate(); err != nil {
		return Model{}, err
	}
	key := ref.String()
	r.mu.RLock()
	manual, ok := r.manual[key]
	r.mu.RUnlock()
	if ok {
		return manual, nil
	}
	if r.catalog == nil {
		return Model{}, fmt.Errorf("model %s is not manually configured and no models.dev catalog is loaded", key)
	}
	providerID, ok := CatalogProviderID(ref.Provider)
	if !ok {
		return Model{}, fmt.Errorf("provider %q has no models.dev mapping; add a manual model for %s", ref.Provider, key)
	}
	info, ok := r.catalog.Lookup(providerID, ref.Model)
	if !ok {
		return Model{}, fmt.Errorf("model %s is absent from models.dev; add a manual model", key)
	}
	return Model{Reference: ref, Info: info}, nil
}

func (r *Registry) ManualModels() []Model {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]Model, 0, len(r.manual))
	for _, model := range r.manual {
		result = append(result, model)
	}
	return result
}

// ModelsFor lists the catalog entries for a models.dev provider id.
func (r *Registry) ModelsFor(catalogProviderID string) []ModelInfo {
	r.mu.RLock()
	catalog := r.catalog
	r.mu.RUnlock()
	if catalog == nil {
		return nil
	}
	return catalog.Models(catalogProviderID)
}
