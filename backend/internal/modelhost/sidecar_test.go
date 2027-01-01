package modelhost

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/digest"
	"github.com/minetake01/pod-harness/backend/internal/sidecar"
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

// installed is a host that runs version 1.0.0 of the stand-in, whose program is
// returned too. What is released is up to the test.
func installed(t *testing.T) (*Host, *releases, []byte) {
	t.Helper()
	dir := t.TempDir()
	installed := sidecar.Open(filepath.Join(dir, "sidecar"), func(string) {})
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
	host, err := open(context.Background(), Config{Dir: dir, SettingsPath: filepath.Join(dir, "models.json")})
	if err != nil {
		t.Fatal(err)
	}
	released := &releases{}
	server := httptest.NewServer(released)
	t.Cleanup(server.Close)
	// Starting also looks for a newer version, beside the test.
	host.sidecar.API = server.URL
	host.sidecar.Asset = func(version, _, _ string) string { return version + ".zip" }
	host.startInstalled(context.Background())
	t.Cleanup(func() {
		host.Close()
		if runtime.GOOS == "windows" {
			// The log and the program stay locked for a moment after the exit.
			time.Sleep(100 * time.Millisecond)
		}
	})
	return host, released, self
}

// releases stands in for GitHub, and has only the newest one.
type releases struct{ newest atomic.Pointer[offered] }

type offered struct {
	version string
	archive []byte
}

func (r *releases) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	newest := r.newest.Load()
	if newest == nil {
		http.NotFound(w, request)
		return
	}
	if request.URL.Path == "/asset" {
		_, _ = w.Write(newest.archive)
		return
	}
	fmt.Fprintf(w, `{"tag_name":"v%s","assets":[{"name":"%s.zip","browser_download_url":"http://%s/asset","size":%d,"digest":"sha256:%s"}]}`,
		newest.version, newest.version, request.Host, len(newest.archive), digest.Of(newest.archive))
}

// release offers a version whose program is the given one.
func (r *releases) release(t *testing.T, host *Host, version string, binary []byte) {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	header := &zip.FileHeader{Name: filepath.Base(host.sidecar.Path(version)), Method: zip.Store}
	header.SetMode(0o700)
	file, err := writer.CreateHeader(header)
	if err == nil {
		_, err = file.Write(binary)
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	r.newest.Store(&offered{version: version, archive: archive.Bytes()})
}

// install waits for what sidecar_install only begins.
func install(t *testing.T, host *Host) SidecarStatus {
	t.Helper()
	current := status(t, host, "sidecar_install")
	for deadline := time.Now().Add(time.Minute); current.Installation != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the installation does not end")
		}
		current = status(t, host, "sidecar_status")
	}
	return current
}

func TestAnUpdateLeavesTheRunningSidecarAloneUntilTheNewOneHasStarted(t *testing.T) {
	host, released, self := installed(t)
	before := host.sidecarProcess()
	released.release(t, host, "2.0.0", []byte("not a program"))
	if got := install(t, host); got.Version != "1.0.0" || !got.Running || got.Problem == "" || host.sidecarProcess() != before {
		t.Fatalf("after an update that does not start: %+v", got)
	}
	released.release(t, host, "3.0.0", self)
	if got := install(t, host); got.Version != "3.0.0" || !got.Running || got.Problem != "" || host.sidecarProcess().Version != "3.0.0" {
		t.Fatalf("after an update: %+v", got)
	}
}

func TestACrashedSidecarIsShownAsStoppedAndCanBeStartedAgain(t *testing.T) {
	host, _, _ := installed(t)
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
}
