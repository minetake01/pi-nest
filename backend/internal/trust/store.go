package trust

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
)

// Store keeps the device log a device has verified, so that nobody can later
// show it an older or a different one.
type Store struct {
	path     string
	mu       sync.Mutex
	hubURL   string
	registry *Registry
	seen     Seen
}

// Seen is the newest set of definitions this device has accepted.
type Seen struct {
	Version int    `json:"version"`
	Digest  string `json:"digest"`
}

type storeFile struct {
	HubURL string   `json:"hub_url,omitempty"`
	Log    []Signed `json:"log"`
	Seen   Seen     `json:"definitions"`
}

func OpenStore(dir string) (*Store, error) {
	store := &Store{path: filepath.Join(dir, "devices.json")}
	raw, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read device log: %w", err)
	}
	var file storeFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", store.path, err)
	}
	if store.registry, err = ReadLog(file.Log); err != nil {
		return nil, fmt.Errorf("%s: %w", store.path, err)
	}
	store.hubURL, store.seen = file.HubURL, file.Seen
	return store, nil
}

// Registry is nil until the device is registered.
func (s *Store) Registry() *Registry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registry
}

func (s *Store) HubURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hubURL
}

func (s *Store) save(hubURL string, registry *Registry, seen Seen) error {
	if err := atomicfile.WriteJSON(s.path, storeFile{HubURL: hubURL, Log: registry.Log(), Seen: seen}); err != nil {
		return fmt.Errorf("write device log: %w", err)
	}
	s.hubURL, s.registry, s.seen = hubURL, registry, seen
	return nil
}

func (s *Store) Seen() Seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen
}

// Accept refuses definitions older than those already accepted, and others that
// claim the same number.
func (s *Store) Accept(next Seen) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if next == s.seen {
		return nil
	}
	if next.Version <= s.seen.Version {
		return fmt.Errorf("Hub が示したスキルと MCP の定義は、この機器が知っているものより古いか、食い違っています")
	}
	return s.save(s.hubURL, s.registry, next)
}

// Pin makes this the log to follow from now on. The caller has established that
// it is the right one.
func (s *Store) Pin(hubURL string, registry *Registry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registry != nil && s.registry.Genesis() == registry.Genesis() {
		// The same team: keep what is known, unless this continues it.
		seen := s.seen
		if len(registry.Log()) < len(s.registry.Log()) {
			registry = s.registry
		}
		return s.save(hubURL, registry, seen)
	}
	return s.save(hubURL, registry, Seen{})
}

// LogRefused is why a device does not believe the log a Hub shows it.
type LogRefused string

func (e LogRefused) Error() string { return string(e) }

// Follow takes over a log that continues the one already known, and reports
// whether anything changed.
func (s *Store) Follow(log []Signed) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registry == nil {
		return false, fmt.Errorf("この機器はまだ登録されていません")
	}
	known := s.registry.Log()
	if len(log) < len(known) {
		return false, LogRefused("Hub が示した機器の記録は、この機器が知っているものより古い内容です")
	}
	registry := s.registry
	for index, signed := range log {
		if index < len(known) {
			if signed.Digest() != known[index].Digest() {
				return false, LogRefused("Hub が示した機器の記録は、この機器が知っているものと食い違っています")
			}
			continue
		}
		next, err := registry.Append(signed)
		if err != nil {
			return false, LogRefused(fmt.Sprintf("Hub が示した機器の記録に、認められない変更があります（%d 件目: %v）", index+1, err))
		}
		registry = next
	}
	if len(log) == len(known) {
		return false, nil
	}
	return true, s.save(s.hubURL, registry, s.seen)
}

// Append adds one entry, which is how the Hub's own log grows.
func (s *Store) Append(signed Signed) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	registry := s.registry
	if registry == nil {
		registry = &Registry{}
	}
	next, err := registry.Append(signed)
	if err != nil {
		return err
	}
	return s.save(s.hubURL, next, s.seen)
}
