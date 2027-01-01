package definitions

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/inside"
)

// validateFilePath accepts only a relative path with its own segments. It is
// stricter than the host file system so that a definition written on one
// system keeps the same meaning on another.
func validateFilePath(name string) error {
	if name == "" || strings.ContainsAny(name, "\\\x00") {
		return fmt.Errorf("フォルダの外を指すか、使えない名前のファイルがあります: %q", name)
	}
	if path.IsAbs(name) || filepath.IsAbs(name) {
		return fmt.Errorf("フォルダの外を指すか、使えない名前のファイルがあります: %q", name)
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("フォルダの外を指すか、使えない名前のファイルがあります: %q", name)
	}
	for _, segment := range strings.Split(clean, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, ":") {
			return fmt.Errorf("フォルダの外を指すか、使えない名前のファイルがあります: %q", name)
		}
	}
	if _, err := inside.Join(".", clean); err != nil {
		return fmt.Errorf("フォルダの外を指すか、使えない名前のファイルがあります: %q", name)
	}
	return nil
}

type folderEntry struct {
	path string
	full string
	size int64
}

func scanFolder(root string) ([]folderEntry, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s はフォルダではありません", root)
	}
	entries := []folderEntry{}
	var total int64
	err = filepath.WalkDir(root, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(relative)
		if err := validateFilePath(name); err != nil {
			return err
		}
		if len(entries) >= MaxArchiveFiles {
			return fmt.Errorf("ファイル数が多すぎます（%d まで）", MaxArchiveFiles)
		}
		if info.Size() > MaxExtractedBytes-total {
			return fmt.Errorf("フォルダが大きすぎます（展開後 %dMB まで）", MaxExtractedBytes>>20)
		}
		total += info.Size()
		entries = append(entries, folderEntry{path: name, full: full, size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	return entries, nil
}

// InspectFolder lists the files a folder would put in an archive.
func InspectFolder(root string) ([]File, error) {
	entries, err := scanFolder(root)
	if err != nil {
		return nil, err
	}
	files := make([]File, 0, len(entries))
	for _, entry := range entries {
		files = append(files, File{Path: entry.path, Size: entry.size})
	}
	return files, nil
}

type cappedBuffer struct {
	bytes.Buffer
	limit int
}

var errArchiveTooLarge = errors.New("archive too large")

func (b *cappedBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > b.limit {
		return 0, errArchiveTooLarge
	}
	return b.Buffer.Write(data)
}

func buildArchive(entries []folderEntry) ([]byte, []File, error) {
	buffer := &cappedBuffer{limit: MaxArchiveBytes}
	writer := zip.NewWriter(buffer)
	files := make([]File, 0, len(entries))
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.path, Method: zip.Deflate}
		header.Modified = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
		out, err := writer.CreateHeader(header)
		if err != nil {
			return nil, nil, err
		}
		input, err := os.Open(entry.full)
		if err != nil {
			return nil, nil, err
		}
		written, copyErr := io.Copy(out, input)
		closeErr := input.Close()
		if copyErr != nil {
			if errors.Is(copyErr, errArchiveTooLarge) {
				return nil, nil, fmt.Errorf("フォルダが大きすぎます（圧縮して %dMB まで）", MaxArchiveBytes>>20)
			}
			return nil, nil, copyErr
		}
		if closeErr != nil {
			return nil, nil, closeErr
		}
		if written != entry.size {
			return nil, nil, fmt.Errorf("%s が読み取り中に変わりました", entry.path)
		}
		files = append(files, File{Path: entry.path, Size: written})
	}
	if err := writer.Close(); err != nil {
		if errors.Is(err, errArchiveTooLarge) {
			return nil, nil, fmt.Errorf("フォルダが大きすぎます（圧縮して %dMB まで）", MaxArchiveBytes>>20)
		}
		return nil, nil, err
	}
	return buffer.Bytes(), files, nil
}

// PackFolder makes the archive of a folder and the file list kept with the
// definition.
func PackFolder(root string) ([]byte, []File, error) {
	entries, err := scanFolder(root)
	if err != nil {
		return nil, nil, err
	}
	if len(entries) == 0 {
		return nil, []File{}, nil
	}
	return buildArchive(entries)
}

func checkArchive(data []byte, name string) ([]*zip.File, error) {
	if len(data) > MaxArchiveBytes {
		return nil, fmt.Errorf("アーカイブが大きすぎます（%dMB まで）", MaxArchiveBytes>>20)
	}
	if digest.Of(data) != name {
		return nil, fmt.Errorf("アーカイブの内容が、記録された検証値と一致しません")
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("アーカイブを読めません: %w", err)
	}
	seen := map[string]bool{}
	var total uint64
	files := make([]*zip.File, 0, len(reader.File))
	for _, file := range reader.File {
		if file.FileInfo().IsDir() || strings.HasSuffix(file.Name, "/") {
			return nil, fmt.Errorf("アーカイブにフォルダの項目があります: %s", file.Name)
		}
		if err := validateFilePath(file.Name); err != nil {
			return nil, err
		}
		if seen[file.Name] {
			return nil, fmt.Errorf("同じ名前のファイルがアーカイブにあります: %s", file.Name)
		}
		seen[file.Name] = true
		if len(files) >= MaxArchiveFiles {
			return nil, fmt.Errorf("ファイル数が多すぎます（%d まで）", MaxArchiveFiles)
		}
		if file.UncompressedSize64 > uint64(MaxExtractedBytes)-total {
			return nil, fmt.Errorf("フォルダが大きすぎます（展開後 %dMB まで）", MaxExtractedBytes>>20)
		}
		total += file.UncompressedSize64
		files = append(files, file)
	}
	return files, nil
}

// CheckArchive checks that data is a valid archive of that digest.
func CheckArchive(data []byte, name string) error {
	_, err := checkArchive(data, name)
	return err
}

// ExtractArchive verifies the archive and writes its files under root.
func ExtractArchive(data []byte, name, root string) error {
	files, err := checkArchive(data, name)
	if err != nil {
		return err
	}
	var total int64
	for _, file := range files {
		target, err := inside.Join(root, file.Name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		input, err := file.Open()
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			_ = input.Close()
			return err
		}
		written, copyErr := io.Copy(output, io.LimitReader(input, MaxExtractedBytes-total+1))
		if copyErr == nil && written > MaxExtractedBytes-total {
			copyErr = fmt.Errorf("フォルダが大きすぎます（展開後 %dMB まで）", MaxExtractedBytes>>20)
		}
		if closeErr := output.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if closeErr := input.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return copyErr
		}
		total += written
	}
	return nil
}
