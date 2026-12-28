package definitions

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var archivePattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// IsArchiveDigest reports whether text names an archive.
func IsArchiveDigest(text string) bool { return archivePattern.MatchString(text) }

// ArchiveDigest is the SHA-256 of an archive, written in hex.
func ArchiveDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// validateFilePath accepts only a relative path with its own segments. It is
// stricter than the host file system so that a definition written on one
// system keeps the same meaning on another.
func validateFilePath(name string) error {
	if name == "" || strings.ContainsAny(name, "\\\x00") {
		return fmt.Errorf("definition file escapes its folder: %q", name)
	}
	if path.IsAbs(name) || filepath.IsAbs(name) {
		return fmt.Errorf("definition file escapes its folder: %q", name)
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("definition file escapes its folder: %q", name)
	}
	for _, segment := range strings.Split(clean, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, ":") {
			return fmt.Errorf("definition file escapes its folder: %q", name)
		}
	}
	if _, err := safeJoin(".", clean); err != nil {
		return fmt.Errorf("definition file escapes its folder: %q", name)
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

// DescribeSkill reads the name and description a folder's SKILL.md gives. The
// folder must have SKILL.md right at its top.
func DescribeSkill(root, fallback string) (string, string, error) {
	target := filepath.Join(root, "SKILL.md")
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("フォルダの直下に SKILL.md がありません")
	}
	input, err := os.Open(target)
	if err != nil {
		return "", "", err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, 1<<20))
	if err != nil {
		return "", "", err
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	fields := map[string]string{}
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			for _, line := range strings.Split(text[4:4+end], "\n") {
				key, value, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				key = strings.TrimSpace(key)
				if key != "name" && key != "description" {
					continue
				}
				value = strings.TrimSpace(value)
				if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
					value = value[1 : len(value)-1]
				}
				fields[key] = value
			}
		}
	}
	name := fields["name"]
	if name == "" {
		name = fallback
	}
	return name, fields["description"], nil
}

type archiveEntry struct {
	path string
	full string
	data []byte
	size int64
}

func (e archiveEntry) open() (io.ReadCloser, error) {
	if e.full != "" {
		return os.Open(e.full)
	}
	return io.NopCloser(bytes.NewReader(e.data)), nil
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

func buildArchive(entries []archiveEntry) ([]byte, []File, error) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	buffer := &cappedBuffer{limit: MaxArchiveBytes}
	writer := zip.NewWriter(buffer)
	files := make([]File, 0, len(entries))
	for _, entry := range entries {
		if err := validateFilePath(entry.path); err != nil {
			return nil, nil, err
		}
		header := &zip.FileHeader{Name: entry.path, Method: zip.Deflate}
		header.Modified = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
		out, err := writer.CreateHeader(header)
		if err != nil {
			return nil, nil, err
		}
		input, err := entry.open()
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
	archiveEntries := make([]archiveEntry, 0, len(entries))
	for _, entry := range entries {
		archiveEntries = append(archiveEntries, archiveEntry{path: entry.path, full: entry.full, size: entry.size})
	}
	return buildArchive(archiveEntries)
}

// PackInlineFiles makes an archive from the files an older definition stored
// inline. It keeps the shape of a migration away from callers.
func PackInlineFiles(files []File) ([]byte, []File, error) {
	if len(files) > MaxArchiveFiles {
		return nil, nil, fmt.Errorf("ファイル数が多すぎます（%d まで）", MaxArchiveFiles)
	}
	entries := make([]archiveEntry, 0, len(files))
	seen := map[string]bool{}
	var total int64
	for _, file := range files {
		if err := validateFilePath(file.Path); err != nil {
			return nil, nil, err
		}
		if seen[file.Path] {
			return nil, nil, fmt.Errorf("同じ名前のファイルがあります: %s", file.Path)
		}
		seen[file.Path] = true
		if file.ContentBase64 == nil {
			return nil, nil, fmt.Errorf("%s のファイルの内容がありません", file.Path)
		}
		data, err := base64.StdEncoding.DecodeString(*file.ContentBase64)
		if err != nil {
			return nil, nil, fmt.Errorf("decode %s: %w", file.Path, err)
		}
		if int64(len(data)) > MaxExtractedBytes-total {
			return nil, nil, fmt.Errorf("フォルダが大きすぎます（展開後 %dMB まで）", MaxExtractedBytes>>20)
		}
		total += int64(len(data))
		entries = append(entries, archiveEntry{path: file.Path, data: data, size: int64(len(data))})
	}
	return buildArchive(entries)
}

func checkArchive(data []byte, digest string) ([]*zip.File, error) {
	if len(data) > MaxArchiveBytes {
		return nil, fmt.Errorf("アーカイブが大きすぎます（%dMB まで）", MaxArchiveBytes>>20)
	}
	if ArchiveDigest(data) != digest {
		return nil, fmt.Errorf("アーカイブの内容が digest と一致しません")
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

// CheckArchive checks that data is a valid archive for digest.
func CheckArchive(data []byte, digest string) error {
	_, err := checkArchive(data, digest)
	return err
}

// ExtractArchive verifies the archive and writes its files under root.
func ExtractArchive(data []byte, digest, root string) error {
	files, err := checkArchive(data, digest)
	if err != nil {
		return err
	}
	var total int64
	for _, file := range files {
		target, err := safeJoin(root, file.Name)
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
