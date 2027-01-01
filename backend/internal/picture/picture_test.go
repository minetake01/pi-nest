package picture

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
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

func TestADecisionModelGetsASizeItTakes(t *testing.T) {
	var animated bytes.Buffer
	if err := gif.Encode(&animated, image.NewPaletted(image.Rect(0, 0, 600, 600), color.Palette{color.Black}), nil); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name          string
		data          []byte
		width, height int
		same          bool
	}{
		{"taken as it is", encoded(t, 800, 600), 800, 600, true},
		{"small", encoded(t, 40, 20), 512, 512, false},
		{"flat", encoded(t, 900, 100), 900, 512, false},
		{"large", encoded(t, 3136, 2000), 1568, 1000, false},
		{"large and flat", encoded(t, 3136, 100), 1568, 512, false},
		{"another kind", animated.Bytes(), 600, 600, false},
	} {
		fitted, err := FitDecision(model.Image{Name: "a", Data: test.data})
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		config, kind, err := image.DecodeConfig(bytes.NewReader(fitted.Data))
		if err != nil || kind != "png" || fitted.MIMEType != "image/png" || fitted.Name != "a" ||
			config.Width != test.width || config.Height != test.height || bytes.Equal(fitted.Data, test.data) != test.same {
			t.Errorf("%s: %s %dx%d, %v", test.name, kind, config.Width, config.Height, err)
		}
	}

	dot := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for at := range dot.Pix {
		dot.Pix[at] = 255 * byte(at%4/3)
	}
	var small bytes.Buffer
	if err := png.Encode(&small, dot); err != nil {
		t.Fatal(err)
	}
	fitted, err := FitDecision(model.Image{Data: small.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	framed, err := png.Decode(bytes.NewReader(fitted.Data))
	if err != nil {
		t.Fatal(err)
	}
	for at, want := range map[image.Point]color.Gray{{X: 0, Y: 0}: {Y: 255}, {X: 254, Y: 255}: {Y: 255}, {X: 255, Y: 255}: {}, {X: 256, Y: 256}: {}, {X: 257, Y: 256}: {Y: 255}} {
		if got := color.GrayModel.Convert(framed.At(at.X, at.Y)); got != want {
			t.Errorf("at %v = %v, want %v", at, got, want)
		}
	}
	if _, err := FitDecision(model.Image{Data: []byte("<svg/>")}); !errors.Is(err, ErrKind) {
		t.Errorf("err = %v", err)
	}
}
