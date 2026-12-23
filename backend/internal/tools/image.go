package tools

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

const (
	// maxImageSide and maxImageBytes are what every provider takes, also in a
	// request with many images.
	maxImageSide  = 2000
	maxImageBytes = 3 * 1024 * 1024
	// maxImagePixels keeps a small file from unpacking into gigabytes.
	maxImagePixels = 100_000_000
	// maxShownBytes bounds an image an answer shows, which is stored as it is.
	maxShownBytes = 10 * 1024 * 1024
)

// imageType is empty for content that models do not accept as an image.
func imageType(content []byte) string {
	switch mimeType := http.DetectContentType(content); mimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mimeType
	}
	return ""
}

// imageForModel scales an image down when a provider would refuse it, and says
// in words what the model is looking at.
func imageForModel(content []byte, mimeType string) (model.Image, string, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return model.Image{}, "", err
	}
	width, height := config.Width, config.Height
	if width*height > maxImagePixels {
		return model.Image{}, "", fmt.Errorf("%dx%d is too large", width, height)
	}
	// Decoded even when it is sent as it is: a provider refuses a broken image,
	// and once in the history it would fail every later call too.
	source, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return model.Image{}, "", err
	}
	note := fmt.Sprintf("[image: %s, %dx%d]", mimeType, width, height)
	if max(width, height) <= maxImageSide && len(content) <= maxImageBytes {
		return model.Image{MIMEType: mimeType, Data: content}, note, nil
	}
	if longest := max(width, height); longest > maxImageSide {
		width, height = max(1, width*maxImageSide/longest), max(1, height*maxImageSide/longest)
	}
	scaled := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), source, source.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	shownType := "image/png"
	if mimeType != "image/jpeg" {
		if err := png.Encode(&encoded, scaled); err != nil {
			return model.Image{}, "", err
		}
	}
	if mimeType == "image/jpeg" || encoded.Len() > maxImageBytes {
		// JPEG has no transparency; without a ground it would turn black.
		opaque := image.NewRGBA(scaled.Bounds())
		draw.Draw(opaque, opaque.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(opaque, opaque.Bounds(), scaled, image.Point{}, draw.Over)
		encoded.Reset()
		shownType = "image/jpeg"
		if err := jpeg.Encode(&encoded, opaque, &jpeg.Options{Quality: 85}); err != nil {
			return model.Image{}, "", err
		}
	}
	if encoded.Len() > maxImageBytes {
		return model.Image{}, "", fmt.Errorf("it is still too large after scaling it to %dx%d", width, height)
	}
	note = fmt.Sprintf("%s\n[shown to you as %s, %dx%d]", note, shownType, width, height)
	return model.Image{MIMEType: shownType, Data: encoded.Bytes()}, note, nil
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
		mimeType := imageType(content)
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			mimeType = "image/svg+xml"
		}
		if mimeType != "" {
			return model.Image{Name: address, MIMEType: mimeType, Data: content}, true
		}
	}
	return model.Image{}, false
}
