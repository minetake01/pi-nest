// Package fetch gets what a person chose to install later: it downloads files
// that must match a known digest, and unpacks release archives.
package fetch

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	maxEntryBytes = 1 << 30
	// stalled is how long a download may bring nothing. The whole may take
	// hours, so it has no limit of its own.
	stalled = time.Minute
)

// File downloads url to path, which exists only once its SHA-256 is right. What
// an interrupted download brought stays beside it, and the next one goes on
// from there. got is told the bytes there are so far.
func File(ctx context.Context, client *http.Client, url, path, digest string, got func(int64)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	part := path + ".part"
	file, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	sum := sha256.New()
	have, err := io.Copy(sum, file)
	if err != nil {
		return err
	}
	matches := func() bool { return strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), digest) }
	if have == 0 || !matches() {
		ctx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		timer := time.AfterFunc(stalled, func() { cancel(fmt.Errorf("download %s: nothing arrived for %s", url, stalled)) })
		defer timer.Stop()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if have > 0 {
			request.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		response, err := client.Do(request)
		if err != nil {
			return failure(ctx, url, err)
		}
		defer response.Body.Close()
		switch response.StatusCode {
		case http.StatusPartialContent:
		case http.StatusOK, http.StatusRequestedRangeNotSatisfiable:
			// The server starts over, or what is here is not a beginning of it.
			sum.Reset()
			have = 0
			if err := file.Truncate(0); err != nil {
				return err
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return err
			}
			if response.StatusCode != http.StatusOK {
				return fmt.Errorf("download %s: the partial file did not fit; try again", url)
			}
		default:
			return fmt.Errorf("download %s: HTTP %d", url, response.StatusCode)
		}
		buffer := make([]byte, 1<<20)
		for {
			count, err := response.Body.Read(buffer)
			timer.Reset(stalled)
			if count > 0 {
				if _, err := file.Write(buffer[:count]); err != nil {
					return err
				}
				sum.Write(buffer[:count])
				have += int64(count)
				if got != nil {
					got(have)
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return failure(ctx, url, err)
			}
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	if !matches() {
		_ = os.Remove(part)
		return fmt.Errorf("download %s: checksum mismatch", url)
	}
	return os.Rename(part, path)
}

func failure(ctx context.Context, url string, err error) error {
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return fmt.Errorf("download %s: %w", url, err)
}

// Unpack extracts a .zip or .tar.gz. Nothing in it can land outside the
// destination.
func Unpack(archive, destination string) error {
	if strings.HasSuffix(archive, ".zip") {
		return unpackZip(archive, destination)
	}
	return unpackTarGz(archive, destination)
}

func unpackZip(path, destination string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		target, err := safeJoin(destination, file.Name)
		if err != nil {
			return err
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		err = copyFile(source, target, file.Mode())
		_ = source.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func unpackTarGz(path, destination string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		target, err := safeJoin(destination, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o700)
		case tar.TypeReg:
			err = copyFile(reader, target, os.FileMode(header.Mode)&0o777)
		case tar.TypeSymlink:
			err = link(header.Linkname, target)
		}
		if err != nil {
			return err
		}
	}
}

// link makes the short names of a shared library, which point at a file beside
// them. No other link is taken.
func link(name, target string) error {
	if name != filepath.Base(name) || name == ".." || name == "." {
		return fmt.Errorf("archive link leaves its directory: %s", name)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.Symlink(name, target)
}

func copyFile(source io.Reader, target string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, io.LimitReader(source, maxEntryBytes)); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func safeJoin(root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("archive entry escapes the install directory: %s", name)
	}
	return filepath.Join(root, clean), nil
}
