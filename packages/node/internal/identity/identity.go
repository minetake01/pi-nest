package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const initialEpoch uint64 = 1

type identityFile struct {
	Version int    `json:"version"`
	Epoch   uint64 `json:"epoch"`
}

// Store owns the persisted connection epoch. The epoch fences an older
// connection after a node restarts; the node id itself stays configuration.
type Store struct {
	mu    sync.Mutex
	path  string
	epoch uint64
}

func Open(stateDir string) (*Store, error) {
	store := &Store{
		path:  filepath.Join(stateDir, "node-identity.json"),
		epoch: initialEpoch,
	}

	raw, err := os.ReadFile(store.path)
	if err == nil {
		var saved identityFile
		if json.Unmarshal(raw, &saved) == nil &&
			saved.Version == 1 &&
			saved.Epoch >= initialEpoch {
			store.epoch = saved.Epoch
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read node identity: %w", err)
	}

	if err := store.persist(store.epoch); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) Current() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

func (s *Store) NextEpoch() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch++
	if err := s.persist(s.epoch); err != nil {
		s.epoch--
		return 0, err
	}
	return s.epoch, nil
}

func (s *Store) persist(epoch uint64) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create node state directory: %w", err)
	}
	raw, err := json.Marshal(identityFile{Version: 1, Epoch: epoch})
	if err != nil {
		return fmt.Errorf("encode node identity: %w", err)
	}
	file, err := os.CreateTemp(dir, "node-identity-*.tmp")
	if err != nil {
		return fmt.Errorf("create node identity temporary file: %w", err)
	}
	tempPath := file.Name()
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(tempPath)
	}
	if err := file.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("set node identity permissions: %w", err)
	}
	if _, err := file.Write(raw); err != nil {
		cleanup()
		return fmt.Errorf("write node identity: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close node identity: %w", err)
	}
	if err := os.Rename(tempPath, s.path); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("replace node identity: %w", err)
	}
	return nil
}
