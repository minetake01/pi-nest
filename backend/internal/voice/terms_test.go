package voice

import (
	"slices"
	"testing"
)

func TestTermsAreNamesAndNotPlainWords(t *testing.T) {
	terms := Terms(
		[]Source{
			{"This is an old note about WebView2 of 8afb56d and POD_HARNESS_NO_NODE.", 0.1},
			{"Fix `createSignal` in apps/desktop/src/Composer.tsx, please. The Memory Runner uses SolidJS.\n```go\nfunc hiddenInFence() {}\n```", 1},
			{"コンポーザーに CLIProxyAPI を足して https://example.com/SomePath を見てください。CLIProxyAPI です。", 1},
		},
		[]string{"Pod Harness"},
		[]string{"backend/internal/modelhost/host.go", "backend/internal/modelhost/sidecar.go"},
	)
	texts := []string{}
	for _, term := range terms {
		texts = append(texts, term.Text)
	}
	for _, want := range []string{"Pod Harness", "createSignal", "Composer.tsx", "SolidJS", "Memory Runner", "CLIProxyAPI", "WebView2", "コンポーザー", "modelhost"} {
		if !slices.Contains(texts, want) {
			t.Errorf("%s is missing in %q", want, texts)
		}
	}
	for _, plain := range []string{"This", "The", "Fix", "please", "hiddenInFence", "SomePath", "example.com", "8afb56d", "POD_HARNESS_NO_NODE"} {
		if slices.Contains(texts, plain) {
			t.Errorf("%s is among %q", plain, texts)
		}
	}
	if texts[0] != "CLIProxyAPI" || slices.Index(texts, "createSignal") > slices.Index(texts, "WebView2") {
		t.Errorf("the most likely words do not come first: %q", texts)
	}
}
