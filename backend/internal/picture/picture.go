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

	"github.com/minetake01/pod-harness/backend/internal/model"
)

const (
	// maxSide and maxBytes are what every provider takes, also in a request with
	// many images.
	maxSide  = 2000
	maxBytes = 3 * 1024 * 1024
	// maxPixels keeps a small file from unpacking into gigabytes.
	maxPixels = 100_000_000
	// Decision models refuse more: Jev took no side of 256 or less and none of
	// 2000, and only PNG and JPEG.
	minDecisionSide = 512
	maxDecisionSide = 1568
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
	source, mimeType, err := open(given.Data)
	if err != nil {
		return given, "", err
	}
	size := source.Bounds().Size()
	about = fmt.Sprintf("%s, %dx%d", mimeType, size.X, size.Y)
	fitted = given
	fitted.MIMEType = mimeType
	if max(size.X, size.Y) <= maxSide && len(given.Data) <= maxBytes {
		return fitted, about, nil
	}
	size = within(size, maxSide)
	scaled := image.NewRGBA(image.Rectangle{Max: size})
	draw.CatmullRom.Scale(scaled, scaled.Bounds(), source, source.Bounds(), draw.Src, nil)
	if fitted.Data, fitted.MIMEType, err = encode(scaled, mimeType == "image/jpeg"); err != nil {
		return given, "", err
	}
	return fitted, fmt.Sprintf("%s, shown to you as %s, %dx%d", about, fitted.MIMEType, size.X, size.Y), nil
}

// FitDecision makes an image one that a decision model takes: a large one is
// scaled down, and a small one gets a white margin, which leaves it sharp.
func FitDecision(given model.Image) (model.Image, error) {
	source, mimeType, err := open(given.Data)
	if err != nil {
		return given, err
	}
	fitted := given
	fitted.MIMEType = mimeType
	size := source.Bounds().Size()
	if (mimeType == "image/png" || mimeType == "image/jpeg") && len(given.Data) <= maxBytes &&
		min(size.X, size.Y) >= minDecisionSide && max(size.X, size.Y) <= maxDecisionSide {
		return fitted, nil
	}
	size = within(size, maxDecisionSide)
	framed := image.NewRGBA(image.Rect(0, 0, max(size.X, minDecisionSide), max(size.Y, minDecisionSide)))
	draw.Draw(framed, framed.Bounds(), image.White, image.Point{}, draw.Src)
	corner := framed.Bounds().Size().Sub(size).Div(2)
	draw.CatmullRom.Scale(framed, image.Rectangle{Min: corner, Max: corner.Add(size)}, source, source.Bounds(), draw.Over, nil)
	if fitted.Data, fitted.MIMEType, err = encode(framed, mimeType == "image/jpeg"); err != nil {
		return given, err
	}
	return fitted, nil
}

// open decodes an image, also to find out whether it is whole.
func open(data []byte) (image.Image, string, error) {
	mimeType := Type(data)
	if mimeType == "" {
		return nil, "", ErrKind
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	if config.Width*config.Height > maxPixels {
		return nil, "", fmt.Errorf("%w: %dx%d", ErrTooBig, config.Width, config.Height)
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return decoded, mimeType, nil
}

// within scales a size down until no side is longer than side.
func within(size image.Point, side int) image.Point {
	longest := max(size.X, size.Y)
	if longest <= side {
		return size
	}
	return image.Pt(max(1, size.X*side/longest), max(1, size.Y*side/longest))
}

// encode writes a PNG, or a JPEG when the image was one or the PNG gets too large.
func encode(drawn *image.RGBA, photo bool) (data []byte, mimeType string, err error) {
	var encoded bytes.Buffer
	mimeType = "image/png"
	if !photo {
		if err := png.Encode(&encoded, drawn); err != nil {
			return nil, "", err
		}
	}
	if photo || encoded.Len() > maxBytes {
		// JPEG has no transparency; without a ground it would turn black.
		opaque := image.NewRGBA(drawn.Bounds())
		draw.Draw(opaque, opaque.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(opaque, opaque.Bounds(), drawn, image.Point{}, draw.Over)
		encoded.Reset()
		mimeType = "image/jpeg"
		if err := jpeg.Encode(&encoded, opaque, &jpeg.Options{Quality: 85}); err != nil {
			return nil, "", err
		}
	}
	if encoded.Len() > maxBytes {
		size := drawn.Bounds().Size()
		return nil, "", fmt.Errorf("%w, also after scaling it to %dx%d", ErrTooBig, size.X, size.Y)
	}
	return encoded.Bytes(), mimeType, nil
}
