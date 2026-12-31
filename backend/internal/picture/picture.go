// Package picture makes the images that enter a conversation ones that every
// provider takes. A provider refuses a broken or too large image, and once in the
// history it would fail every later call too.
package picture

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"net/http"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

const (
	// maxSide and maxBytes are what every provider takes, also in a request with
	// many images.
	maxSide  = 2000
	maxBytes = 3 * 1024 * 1024
	// maxPixels keeps a small file from unpacking into gigabytes.
	maxPixels = 100_000_000
)

// Why an image cannot be shown to a model.
var (
	ErrKind    = errors.New("models take only PNG, JPEG, GIF and WebP")
	ErrDamaged = errors.New("it is damaged")
	ErrTooBig  = errors.New("it is too large")
)

// Type is empty for content that models do not accept as an image.
func Type(content []byte) string {
	switch mimeType := http.DetectContentType(content); mimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mimeType
	}
	return ""
}

// Fit scales an image down when a provider would refuse it, and says in words what
// the model is looking at.
func Fit(given model.Image) (fitted model.Image, about string, err error) {
	mimeType := Type(given.Data)
	if mimeType == "" {
		return given, "", ErrKind
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(given.Data))
	if err != nil {
		return given, "", fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	width, height := config.Width, config.Height
	if width*height > maxPixels {
		return given, "", fmt.Errorf("%w: %dx%d", ErrTooBig, width, height)
	}
	// Decoded even when it is taken as it is, to find out whether it is whole.
	source, _, err := image.Decode(bytes.NewReader(given.Data))
	if err != nil {
		return given, "", fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	about = fmt.Sprintf("%s, %dx%d", mimeType, width, height)
	fitted = given
	fitted.MIMEType = mimeType
	if max(width, height) <= maxSide && len(given.Data) <= maxBytes {
		return fitted, about, nil
	}
	if longest := max(width, height); longest > maxSide {
		width, height = max(1, width*maxSide/longest), max(1, height*maxSide/longest)
	}
	scaled := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), source, source.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	fitted.MIMEType = "image/png"
	if mimeType != "image/jpeg" {
		if err := png.Encode(&encoded, scaled); err != nil {
			return given, "", err
		}
	}
	if mimeType == "image/jpeg" || encoded.Len() > maxBytes {
		// JPEG has no transparency; without a ground it would turn black.
		opaque := image.NewRGBA(scaled.Bounds())
		draw.Draw(opaque, opaque.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(opaque, opaque.Bounds(), scaled, image.Point{}, draw.Over)
		encoded.Reset()
		fitted.MIMEType = "image/jpeg"
		if err := jpeg.Encode(&encoded, opaque, &jpeg.Options{Quality: 85}); err != nil {
			return given, "", err
		}
	}
	if encoded.Len() > maxBytes {
		return given, "", fmt.Errorf("%w, also after scaling it to %dx%d", ErrTooBig, width, height)
	}
	fitted.Data = encoded.Bytes()
	return fitted, fmt.Sprintf("%s, shown to you as %s, %dx%d", about, fitted.MIMEType, width, height), nil
}
