package snapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/packed"
)

// Digest is the lowercase SHA-256 of a snapshot's bytes.
type Digest string

func (d Digest) String() string { return string(d) }

func DigestOf(data []byte) Digest {
	sum := sha256.Sum256(data)
	return Digest(hex.EncodeToString(sum[:]))
}

// Store is a content-addressed, write-once snapshot store. A snapshot's key is
// the hash of its content before compression, so the same bytes are written once and a different value
// can never replace an existing snapshot.
type Store struct {
	root     string
	uploader func(ctx context.Context, digest Digest, data []byte) error
}

func Open(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("snapshot root is required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create snapshot root: %w", err)
	}
	return &Store{root: root}, nil
}

func (s *Store) Put(data []byte) (Digest, error) {
	digest := DigestOf(data)
	path := s.path(digest)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create snapshot directory: %w", err)
	}

	if _, err := os.Stat(path); err == nil {
		if _, err := read(path, digest); err != nil {
			return "", err
		}
		return s.finish(digest, data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat snapshot: %w", err)
	}

	stored, err := packed.Pack(data)
	if err != nil {
		return "", fmt.Errorf("compress snapshot: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".snapshot-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create snapshot temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("set snapshot permissions: %w", err)
	}
	if _, err := temp.Write(stored); err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("write snapshot: %w", err)
	}
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("close snapshot: %w", err)
	}

	// A hard link publishes the complete temp file only if the digest path does
	// not exist. Unlike rename, it cannot replace an existing snapshot.
	if err := os.Link(tempPath, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			if _, verifyErr := read(path, digest); verifyErr != nil {
				return "", verifyErr
			}
			return s.finish(digest, data)
		}
		return "", fmt.Errorf("publish snapshot: %w", err)
	}
	return s.finish(digest, data)
}

// SetUploader is told of every snapshot after the local copy is verified, so
// that it also gets to the Hub. When it fails, so does the Put: a snapshot that
// stays on this node alone does not survive the device.
func (s *Store) SetUploader(uploader func(ctx context.Context, digest Digest, data []byte) error) {
	s.uploader = uploader
}

func (s *Store) finish(digest Digest, data []byte) (Digest, error) {
	if s.uploader != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.uploader(ctx, digest, data); err != nil {
			return "", fmt.Errorf("upload snapshot %s: %w", digest, err)
		}
	}
	return digest, nil
}

func (s *Store) Get(digest Digest) ([]byte, error) {
	if !validDigest(digest) {
		return nil, fmt.Errorf("invalid snapshot digest %q", digest)
	}
	return read(s.path(digest), digest)
}

// Packed returns the stored form of a snapshot, which is compressed.
func (s *Store) Packed(digest Digest) ([]byte, error) {
	if !validDigest(digest) {
		return nil, fmt.Errorf("invalid snapshot digest %q", digest)
	}
	return os.ReadFile(s.path(digest))
}

func read(path string, digest Digest) ([]byte, error) {
	stored, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read snapshot %s: %w", digest, err)
	}
	data, err := packed.Unpack(stored)
	if err != nil {
		return nil, fmt.Errorf("decompress snapshot %s: %w", digest, err)
	}
	if DigestOf(data) != digest {
		return nil, fmt.Errorf("snapshot %s failed hash verification", digest)
	}
	return data, nil
}

func (s *Store) Has(digest Digest) bool {
	if !validDigest(digest) {
		return false
	}
	_, err := os.Stat(s.path(digest))
	return err == nil
}

// Remove deletes a snapshot that nothing refers to any more.
func (s *Store) Remove(digest Digest) error {
	if !validDigest(digest) {
		return fmt.Errorf("invalid snapshot digest %q", digest)
	}
	if err := os.Remove(s.path(digest)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove snapshot %s: %w", digest, err)
	}
	return nil
}

func (s *Store) path(digest Digest) string {
	value := string(digest)
	return filepath.Join(s.root, value[:2], value+".gz")
}

func validDigest(digest Digest) bool {
	if len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(string(digest))
	return err == nil && strings.ToLower(string(digest)) == string(digest)
}
