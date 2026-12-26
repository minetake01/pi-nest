// Package spill keeps oversized tool results on disk. The model reads a
// bounded preview and can fetch the rest through the read tool, so a verbose
// result never consumes the next model request in full.
package spill

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Store writes spill files under one root, in a directory per session.
type Store struct {
	root string
}

// Open prepares the store's root. The directory is the node's alone.
func Open(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("spill root is required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create spill root: %w", err)
	}
	return &Store{root: root}, nil
}

// Spill stores the bytes and says where they went. The file is created
// exclusively and only the owner can read it, so a path planted by something
// else cannot stand in for the store's own.
func (s *Store) Spill(sessionID, suggestedName string, data []byte) (string, error) {
	if s == nil {
		return "", fmt.Errorf("spill store is not configured")
	}
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("session id is required")
	}
	digest := sha256.Sum256([]byte(sessionID))
	dir := filepath.Join(s.root, "session-"+hex.EncodeToString(digest[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create spill directory: %w", err)
	}
	name := suggestedName
	if index := strings.LastIndexAny(name, `\/`); index >= 0 {
		name = name[index+1:]
	}
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"|?*`, r) || r < 0x20 {
			return '-'
		}
		return r
	}, name)
	if name == "" || name == "." {
		name = "output"
	}
	path := filepath.Join(dir, randomName()+"-"+name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create spill file: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return "", fmt.Errorf("write spill file: %w", err)
	}
	return path, nil
}

// Adopt moves a file the shell already wrote into the session's spill
// directory. The file's bytes are not touched, only its place.
func (s *Store) Adopt(tempPath, sessionID, suggestedName string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("spill store is not configured")
	}
	dir, err := s.sessionDir(sessionID)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, randomName()+"-"+filepath.Base(tempPath))
	if err := os.Rename(tempPath, path); err != nil {
		return "", fmt.Errorf("move output into the spill store: %w", err)
	}
	return path, nil
}

// TempFile makes the session a scratch file in its own spill directory, so a
// file the shell is writing can later be moved into place by a rename: a
// move across volumes would fail, and with it the whole output.
func (s *Store) TempFile(sessionID, prefix string) (*os.File, error) {
	if s == nil {
		return nil, fmt.Errorf("spill store is not configured")
	}
	dir, err := s.sessionDir(sessionID)
	if err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, prefix+"-*")
	if err != nil {
		return nil, fmt.Errorf("create the session's scratch file: %w", err)
	}
	return file, nil
}

func (s *Store) sessionDir(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("session id is required")
	}
	digest := sha256.Sum256([]byte(sessionID))
	dir := filepath.Join(s.root, "session-"+hex.EncodeToString(digest[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create spill directory: %w", err)
	}
	return dir, nil
}
