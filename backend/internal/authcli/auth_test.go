package authcli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

func TestAuthSetListRemoveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	env := func(key string) string {
		if key == "POD_HARNESS_MODEL_SETTINGS" {
			return path
		}
		return ""
	}
	initial := `{"providers":{"openai-compatible":{"base_url":"https://example.test/v1"}},"manual_models":[{"backend":"direct","provider":"openai-compatible","model":"m","name":"M","capabilities":{"tools":true}}]}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"set", "direct:openai-compatible"}, env, strings.NewReader("sk-secret\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("set code=%d stderr=%s", code, stderr.String())
	}
	settings, err := model.LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Providers["openai-compatible"].APIKey != "sk-secret" {
		t.Fatalf("providers = %+v", settings.Providers)
	}
	if settings.Providers["openai-compatible"].BaseURL != "https://example.test/v1" {
		t.Fatalf("base_url was lost: %+v", settings.Providers["openai-compatible"])
	}
	if len(settings.ManualModels) != 1 {
		t.Fatalf("manual models were lost: %+v", settings.ManualModels)
	}

	stdout.Reset()
	if code := Run([]string{"list"}, env, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("list code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "openai-compatible") {
		t.Fatalf("list output = %q", stdout.String())
	}

	stdout.Reset()
	if code := Run([]string{"remove", "openai-compatible"}, env, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("remove code=%d stderr=%s", code, stderr.String())
	}
	settings, _ = model.LoadSettings(path)
	if settings.Providers["openai-compatible"].APIKey != "" {
		t.Fatalf("credential was not removed: %+v", settings.Providers)
	}
	if _, exists := settings.Providers["openai-compatible"]; !exists {
		t.Fatal("provider entry with base_url should remain after removing the key")
	}
}

func TestAuthTakesOnlyWhatItCanUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	env := func(key string) string {
		if key == "POD_HARNESS_MODEL_SETTINGS" {
			return path
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{{}, {"set"}, {"list", "openai"}, {"show", "openai"}, {"set", "openai", "sk-argument"}, {"set", "unknown"}, {"remove", "openai"}} {
		if code := Run(args, env, strings.NewReader("sk-test\n"), &stdout, &stderr); code == 0 {
			t.Errorf("%q succeeded", args)
		}
	}
	if code := Run([]string{"set", "openai"}, env, strings.NewReader("\n"), &stdout, &stderr); code == 0 {
		t.Fatal("empty key was accepted")
	}
	if code := Run([]string{"set", "openai"}, env, strings.NewReader("sk-test"), &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	if code := Run([]string{"remove", "openai"}, env, nil, &stdout, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	if settings, err := model.LoadSettings(path); err != nil || len(settings.Providers) != 0 {
		t.Fatalf("left behind: %+v, %v", settings, err)
	}
}
