package picture

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

func encoded(t *testing.T, width, height int) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestAnImageIsMadeToFitWhatProvidersTake(t *testing.T) {
	small := encoded(t, 30, 20)
	fitted, about, err := Fit(model.Image{Name: "a", MIMEType: "image/jpeg", Data: small})
	if err != nil || !bytes.Equal(fitted.Data, small) || fitted.MIMEType != "image/png" || fitted.Name != "a" || about != "image/png, 30x20" {
		t.Fatalf("small: %s %q %v", fitted.MIMEType, about, err)
	}

	fitted, about, err = Fit(model.Image{Data: encoded(t, 5000, 1000)})
	if err != nil {
		t.Fatal(err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(fitted.Data))
	if err != nil || config.Width != 2000 || config.Height != 400 {
		t.Fatalf("scaled to %dx%d, %v", config.Width, config.Height, err)
	}
	if !strings.Contains(about, "5000x1000") || !strings.Contains(about, "2000x400") {
		t.Fatalf("about = %q", about)
	}

	for want, data := range map[error][]byte{ErrDamaged: small[:len(small)-20], ErrKind: []byte("<svg/>")} {
		if _, _, err := Fit(model.Image{MIMEType: "image/png", Data: data}); !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	}
}
