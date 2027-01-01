package tools

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/picture"
)

// maxShownBytes bounds an image an answer shows, which is stored as it is.
const maxShownBytes = 10 * 1024 * 1024

// fit makes the images ones that every provider takes, and says in words what the
// model is looking at. An image that cannot be shown is only said to be there.
func (r Result) fit() Result {
	if r.fitted || len(r.Images) == 0 {
		return r
	}
	shown, lines := []model.Image{}, []string{}
	for index, given := range r.Images {
		name := "image"
		if len(r.Images) > 1 {
			name = fmt.Sprintf("image %d", index+1)
		}
		image, about, err := picture.Fit(given)
		if err != nil {
			lines = append(lines, fmt.Sprintf("[%s not shown: %v]", name, err))
			continue
		}
		shown = append(shown, image)
		lines = append(lines, fmt.Sprintf("[%s: %s]", name, about))
	}
	r.Images, r.fitted = shown, true
	r.Text = strings.TrimSpace(r.Text + "\n" + strings.Join(lines, "\n"))
	return r
}

// A drive letter is not a scheme.
var urlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]+:`)

// ImageFile reads the local image that an answer refers to by address. It
// reports false when the address leads to no image that can be shown.
func ImageFile(cwd, address string) (model.Image, bool) {
	candidates := []string{address}
	if decoded, err := url.PathUnescape(address); err == nil && decoded != address {
		candidates = append(candidates, decoded)
	}
	for _, candidate := range candidates {
		if rest, ok := strings.CutPrefix(candidate, "file:///"); ok {
			candidate = rest
			if filepath.Separator == '/' {
				candidate = "/" + rest
			}
		}
		// Two slashes name another machine; an answer must not make this one call it.
		if urlScheme.MatchString(candidate) || strings.HasPrefix(filepath.ToSlash(candidate), "//") {
			continue
		}
		path, err := resolvePath(cwd, candidate)
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxShownBytes {
			continue
		}
		content, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		mimeType := picture.Type(content)
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			mimeType = "image/svg+xml"
		}
		if mimeType != "" {
			return model.Image{Name: address, MIMEType: mimeType, Data: content}, true
		}
	}
	return model.Image{}, false
}
