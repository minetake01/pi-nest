// Package atomicfile replaces files as a whole: a reader, or a program that
// starts after a crash, finds the old content or the new one and never a part.
package atomicfile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Private is the mode of everything Pod Harness keeps for itself.
const Private fs.FileMode = 0o600

// Write puts data in the place of the file, and creates its folder if needed.
func Write(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file readable by its owner only.
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err == nil {
		err = temp.Chmod(mode)
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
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

// WriteJSON writes a value that only this user may read.
func WriteJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return Write(path, append(data, '\n'), Private)
}
