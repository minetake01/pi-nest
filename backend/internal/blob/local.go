package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

type Local struct{ root string }

type storedMetadata struct {
	ContentType  *string `json:"contentType"`
	ETag         string  `json:"etag"`
	Size         int64   `json:"size"`
	LastModified string  `json:"lastModified"`
}

func NewLocal(root string) (*Local, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &Local{root: absolute}, nil
}

func (l *Local) target(key string) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	relative := filepath.FromSlash(key)
	// Windows also gives drive letters and device names a meaning of their own.
	if !filepath.IsLocal(relative) {
		return "", domain.InvalidBlobKey(key, "key escapes the blob root")
	}
	return filepath.Join(l.root, relative), nil
}

func (l *Local) metadataPath(key string) string {
	digest := sha256.Sum256([]byte(key))
	return filepath.Join(l.root, metadataDir, hex.EncodeToString(digest[:])+".json")
}

func (l *Local) Put(_ context.Context, key string, data []byte, contentType string) (Metadata, error) {
	target, err := l.target(key)
	if err != nil {
		return Metadata{}, err
	}
	digest := sha256.Sum256(data)
	stored := storedMetadata{
		ContentType: &contentType, ETag: hex.EncodeToString(digest[:]),
		Size: int64(len(data)), LastModified: domain.Now(),
	}
	metadata, err := json.Marshal(stored)
	if err != nil {
		return Metadata{}, err
	}
	if err := writeAtomically(target, data); err != nil {
		return Metadata{}, err
	}
	if err := writeAtomically(l.metadataPath(key), append(metadata, '\n')); err != nil {
		return Metadata{}, err
	}
	return Metadata{Key: key, Size: stored.Size, ContentType: stored.ContentType, ETag: &stored.ETag, LastModified: stored.LastModified}, nil
}

func (l *Local) Get(ctx context.Context, key string) (Object, error) {
	target, err := l.target(key)
	if err != nil {
		return Object{}, err
	}
	data, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return Object{}, domain.BlobNotFound(key)
	}
	if err != nil {
		return Object{}, err
	}
	metadata, err := l.Head(ctx, key)
	if err != nil {
		return Object{}, err
	}
	if metadata == nil {
		return Object{}, domain.BlobNotFound(key)
	}
	return Object{Metadata: *metadata, Data: data}, nil
}

func (l *Local) Head(_ context.Context, key string) (*Metadata, error) {
	target, err := l.target(key)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, domain.InvalidBlobKey(key, "target is not a regular file")
	}
	metadata := &Metadata{
		Key: key, Size: info.Size(),
		LastModified: info.ModTime().UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	raw, err := os.ReadFile(l.metadataPath(key))
	if errors.Is(err, fs.ErrNotExist) {
		return metadata, nil
	}
	if err != nil {
		return nil, err
	}
	var stored storedMetadata
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("read metadata of blob %s: %w", key, err)
	}
	metadata.ContentType, metadata.ETag = stored.ContentType, &stored.ETag
	return metadata, nil
}

func writeAtomically(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "blob-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// Windows refuses to replace a file while a reader still has it open.
	for attempt := 0; ; attempt++ {
		err = os.Rename(temp.Name(), path)
		if err == nil || attempt == 20 || !errors.Is(err, fs.ErrPermission) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
