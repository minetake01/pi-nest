// Package packed is the compressed form in which session history is stored.
package packed

import (
	"sync"

	"github.com/klauspost/compress/zstd"
)

// The history is written once and kept for years, so it is worth the slowest
// level: a part of a context still takes less than a millisecond. Both are kept,
// because making one takes longer than using it for a small part.
var (
	encoder = sync.OnceValues(func() (*zstd.Encoder, error) {
		return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1))
	})
	decoder = sync.OnceValues(func() (*zstd.Decoder, error) {
		return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	})
)

// Ending is what the names of packed files end with.
const Ending = ".zst"

func Pack(data []byte) ([]byte, error) {
	writer, err := encoder()
	if err != nil {
		return nil, err
	}
	return writer.EncodeAll(data, nil), nil
}

func Unpack(data []byte) ([]byte, error) {
	reader, err := decoder()
	if err != nil {
		return nil, err
	}
	return reader.DecodeAll(data, nil)
}
