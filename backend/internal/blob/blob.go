// Package blob stores the Hub's objects: memory state, definitions, context
// snapshots and event attachments.
package blob

import (
	"context"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

const metadataDir = ".pi-nest-metadata"

type Metadata struct {
	Key          string  `json:"key"`
	Size         int64   `json:"size"`
	ContentType  *string `json:"contentType"`
	ETag         *string `json:"etag"`
	LastModified string  `json:"lastModified"`
}

type Object struct {
	Metadata
	Data []byte
}

// Store reports a missing object from Get as a blob_not_found domain error and
// from Head as nil.
type Store interface {
	Put(ctx context.Context, key string, data []byte, contentType string) (Metadata, error)
	Get(ctx context.Context, key string) (Object, error)
	Head(ctx context.Context, key string) (*Metadata, error)
}

func checkKey(key string) error {
	switch {
	case key == "":
		return domain.InvalidBlobKey(key, "key is empty")
	case strings.Contains(key, "\x00"):
		return domain.InvalidBlobKey(key, "key contains NUL")
	case strings.Contains(key, `\`):
		return domain.InvalidBlobKey(key, "use forward slashes in keys")
	case strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/"):
		return domain.InvalidBlobKey(key, "key must be a relative object path")
	}
	segments := strings.Split(key, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return domain.InvalidBlobKey(key, "key contains an empty or dot segment")
		}
	}
	if segments[0] == metadataDir {
		return domain.InvalidBlobKey(key, metadataDir+" is reserved for blob metadata")
	}
	return nil
}
