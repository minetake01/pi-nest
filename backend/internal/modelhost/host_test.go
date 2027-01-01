package modelhost

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTheProviderIsAskedOnceWhetherADecisionModelLooksAtImages(t *testing.T) {
	status, asked := http.StatusInternalServerError, 0
	settings := &model.Settings{Providers: map[string]model.ProviderCredential{model.ProviderOpenCodeGo: {APIKey: "sk-test"}}}
	host := &Host{
		config: Config{Logger: func(string) {}}, settings: settings, registry: model.NewRegistry(nil), deciding: map[model.Reference]bool{},
		factory: model.NewFactory(model.FactoryConfig{Settings: settings, HTTPClient: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			asked++
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(
				`{"data":[{"id":"jev","type":"decision","modalities":{"input":["text","image/png"]}}]}`))}, nil
		})}}),
	}
	jev := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenCodeGo, Model: "jev"}
	if host.DecidesOnImages(context.Background(), jev) {
		t.Fatal("images for a model nothing is known about")
	}
	// A failure is not remembered.
	status = http.StatusOK
	for range 2 {
		if !host.DecidesOnImages(context.Background(), jev) {
			t.Fatal("no images for a model that looks at them")
		}
	}
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
}
