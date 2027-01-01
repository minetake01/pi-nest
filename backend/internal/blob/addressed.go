package blob

import (
	"context"
	"errors"
	"net/http"

	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/packed"
)

// Addressed keeps objects under the digest of their content. The content is
// checked whenever it is read, and a damaged object counts as missing when it is
// put again, so that another upload repairs it.
type Addressed struct {
	Store               Store
	Prefix, ContentType string
	// Packed keeps the objects compressed. Their digest is that of the content.
	Packed bool
}

func (a Addressed) Get(ctx context.Context, name string) ([]byte, error) {
	object, err := a.Store.Get(ctx, a.Prefix+name)
	if err != nil {
		return nil, err
	}
	data := object.Data
	if a.Packed {
		data, err = packed.Unpack(data)
	}
	if err != nil || digest.Of(data) != name {
		return nil, domain.HTTPError(http.StatusInternalServerError, corrupt, "The stored object "+name+" is damaged")
	}
	return data, nil
}

const corrupt = "blob_corrupt"

// Has says whether there is an object of that name.
func (a Addressed) Has(ctx context.Context, name string) (bool, error) {
	metadata, err := a.Store.Head(ctx, a.Prefix+name)
	return metadata != nil, err
}

// Put stores data, whose digest is name, unless it is there already.
func (a Addressed) Put(ctx context.Context, name string, data []byte) (existed bool, err error) {
	if digest.Of(data) != name {
		return false, domain.HTTPError(http.StatusBadRequest, "digest_mismatch", "The content does not match its digest")
	}
	_, err = a.Get(ctx, name)
	if err == nil {
		return true, nil
	}
	var failure *domain.Error
	if !errors.As(err, &failure) || (failure.Code != corrupt && failure.HTTP != http.StatusNotFound) {
		return false, err
	}
	if a.Packed {
		if data, err = packed.Pack(data); err != nil {
			return false, err
		}
	}
	_, err = a.Store.Put(ctx, a.Prefix+name, data, a.ContentType)
	return false, err
}
