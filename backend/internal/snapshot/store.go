package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/packed"
)

// Digest is the lowercase SHA-256 of a snapshot's bytes.
type Digest string

func (d Digest) String() string { return string(d) }

func DigestOf(data []byte) Digest { return Digest(digest.Of(data)) }

// Store is a content-addressed, write-once snapshot store. A snapshot's key is
// the hash of its content before compression, so the same bytes are written once
// and a different value can never replace an existing snapshot.
type Store struct {
	root   string
	stored func(context.Context, Digest) error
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
	name := DigestOf(data)
	path := s.path(name)
	if _, err := read(path, name); err != nil {
		// It is new, or damaged: then this repairs it.
		stored, err := packed.Pack(data)
		if err != nil {
			return "", fmt.Errorf("compress snapshot: %w", err)
		}
		if err := atomicfile.Write(path, stored, atomicfile.Private); err != nil {
			return "", fmt.Errorf("write snapshot: %w", err)
		}
	}
	return s.finish(name)
}

// OnStored is told of every snapshot once it is safely here. When it fails, so
// does the Put: a snapshot that nobody will bring to the Hub does not survive
// the device.
func (s *Store) OnStored(stored func(context.Context, Digest) error) { s.stored = stored }

func (s *Store) finish(digest Digest) (Digest, error) {
	if s.stored != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.stored(ctx, digest); err != nil {
			return "", fmt.Errorf("queue snapshot %s: %w", digest, err)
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
	return filepath.Join(s.root, value[:2], value+packed.Ending)
}

func validDigest(name Digest) bool { return digest.Valid(string(name)) }
