package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/modelhost"
)

// openModels saves the settings, when given, and opens them the way a node does.
func openModels(t *testing.T, stateDir string, settings *model.Settings) *modelhost.Host {
	t.Helper()
	path := filepath.Join(stateDir, "models.json")
	if settings != nil {
		if err := settings.Save(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stateDir, "models.dev.json"), []byte(`{"x":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	host, err := modelhost.Open(context.Background(), modelhost.Config{Dir: stateDir, SettingsPath: path})
	if err != nil {
		t.Fatal(err)
	}
	return host
}
