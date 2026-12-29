// Package packed is the compressed form in which session history is stored.
package packed

import (
	"bytes"
	"compress/gzip"
	"io"

	"github.com/klauspost/compress/zstd"
)

// Pack is for what is written once and kept.
func Pack(data []byte) ([]byte, error) { return pack(data, gzip.DefaultCompression) }

// PackFast is for what is rewritten all the time.
func PackFast(data []byte) ([]byte, error) { return pack(data, gzip.BestSpeed) }

func pack(data []byte, level int) ([]byte, error) {
	var buffer bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buffer, level)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func Unpack(data []byte) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

// Archive is for long texts that are seldom read again. It takes longer than
// Pack, and the result is smaller and much faster to read.
func Archive(data []byte) ([]byte, error) {
	writer, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer writer.Close()
	return writer.EncodeAll(data, nil), nil
}

func Unarchive(data []byte) ([]byte, error) {
	reader, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return reader.DecodeAll(data, nil)
}
