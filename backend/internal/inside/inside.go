// Package inside keeps what is unpacked in the folder it is unpacked to.
package inside

import (
	"fmt"
	"path/filepath"
)

// Join is the place of a file with that name in a folder. A name that leads out of
// the folder, or that means something else to this system, is refused.
func Join(root, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("フォルダの外を指すか、使えない名前のファイルがあります: %q", name)
	}
	return filepath.Join(root, clean), nil
}
