package modelhost

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/sidecar"
)

// TestMain lets a copy of this test binary stand in for CLIProxyAPI.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "--config" {
		config, err := os.ReadFile(os.Args[2])
		if err != nil {
			panic(err)
		}
		port := regexp.MustCompile(`port: (\d+)`).FindSubmatch(config)[1]
		http.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"data":[{"id":"gpt-sub","owned_by":"codex"}]}`)
		})
		http.HandleFunc("/crash", func(http.ResponseWriter, *http.Request) { os.Exit(3) })
		panic(http.ListenAndServe("127.0.0.1:"+string(port), nil))
	}
	os.Exit(m.Run())
}

func status(t *testing.T, host *Host, operation string) SidecarStatus {
	t.Helper()
	result, ok, err := host.Handle(context.Background(), operation, json.RawMessage(`{}`))
	if err != nil || !ok {
		t.Fatalf("%s: %v, %v", operation, ok, err)
	}
	return result.(SidecarStatus)
}

func TestACrashedSidecarIsShownAsStoppedAndCanBeStartedAgain(t *testing.T) {
	dir := t.TempDir()
	installed := sidecar.Open(filepath.Join(dir, "sidecar"))
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	binary := installed.Path("1.0.0")
	if err := os.MkdirAll(filepath.Dir(binary), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, self, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := installed.Use("1.0.0", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.dev.json"), []byte(`{"x":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	host, err := Open(context.Background(), Config{Dir: dir, SettingsPath: filepath.Join(dir, "models.json")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	const reference = "sidecar:codex/gpt-sub"
	if _, err := host.Usable(reference); err != nil || !status(t, host, "sidecar_status").Running || len(host.Models()) != 1 {
		t.Fatalf("the installed sidecar did not start: %v", err)
	}

	_, _ = http.Get(host.sidecarProcess().BaseURL + "/crash")
	for deadline := time.Now().Add(5 * time.Second); status(t, host, "sidecar_status").Running; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the crashed sidecar still counts as running")
		}
	}
	if _, err := host.Usable(reference); err == nil || len(host.Models()) != 0 {
		t.Fatal("models of the crashed sidecar are still offered")
	}

	if !status(t, host, "sidecar_start").Running {
		t.Fatal("the sidecar did not start again")
	}
	if _, err := host.Usable(reference); err != nil {
		t.Fatal(err)
	}
	host.Close()
	if runtime.GOOS == "windows" {
		// The log and the program stay locked for a moment after the exit.
		time.Sleep(100 * time.Millisecond)
	}
}
