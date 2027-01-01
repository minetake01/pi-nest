package program

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/digest"
)

// releases serves the releases of a program whose archive holds the given file.
func releases(t *testing.T, tag, inside, sum string) *Program {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	file, err := writer.Create("folder/" + inside)
	if err == nil {
		_, err = file.Write([]byte("binary of " + tag))
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if sum == "" {
		sum = digest.Of(archive.Bytes())
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test/tool/releases/latest", "/repos/test/tool/releases/tags/b7":
			name := tag
			if strings.HasSuffix(r.URL.Path, "b7") {
				name = "b7"
			}
			_, _ = fmt.Fprintf(w, `{"tag_name":%q,"body":"see b7","assets":[{"name":"tool-%s.zip","browser_download_url":"http://%s/asset","size":%d,"digest":"sha256:%s"}]}`,
				name, strings.TrimPrefix(name, "v"), r.Host, archive.Len(), sum)
		case "/asset":
			_, _ = w.Write(archive.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	p := Open(Definition{
		Name: "Tool", Repository: "test/tool", Binary: "Tool", Aliases: []string{"tool-cli"},
		Asset: func(version, goos, _ string) string {
			if goos != "windows" {
				return ""
			}
			return "tool-" + version + ".zip"
		},
	}, t.TempDir(), func(string) {})
	t.Cleanup(p.Close)
	p.API, p.GOOS = server.URL, "windows"
	return p
}

func (p *Program) put(t *testing.T, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.Path(version)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Path(version), []byte(version), 0o700); err != nil {
		t.Fatal(err)
	}
}

func works() error { return nil }

func install(p *Program, try func() error) (string, error) {
	release, err := p.Check(context.Background())
	if err == nil {
		err = p.Get(context.Background(), release, nil)
	}
	if err == nil {
		err = p.Use(release.Version, try)
	}
	return release.Version, err
}

func TestAnUpdateKeepsTheVersionBeforeAndDropsOlderOnes(t *testing.T) {
	// The release has another name for the file.
	p := releases(t, "v3.0", "tool-cli.exe", "")
	for _, version := range []string{"1.0", "2.0"} {
		p.put(t, version)
		if err := p.Use(version, works); err != nil {
			t.Fatal(err)
		}
	}
	if status := p.Status(); status.Version != "2.0" || status.UpdateAvailable || status.Latest != "" {
		t.Fatalf("before the check: %+v", status)
	}
	if version, err := install(p, works); err != nil || version != "3.0" {
		t.Fatalf("installed %q, %v", version, err)
	}
	if status := p.Status(); status.Version != "3.0" || status.Latest != "3.0" || status.UpdateAvailable {
		t.Fatalf("status = %+v", status)
	}
	if p.has("1.0") || !p.has("2.0") || !p.has("3.0") {
		t.Fatal("not the last two versions are kept")
	}
	if left, _ := os.ReadDir(p.dir); len(left) != 2 {
		t.Fatalf("left behind: %v", left)
	}
	broken := errors.New("broken")
	if err := p.Run(func(string) error { return broken }); err != broken || p.Version() != "3.0" {
		t.Fatalf("none works, but %q is used: %v", p.Version(), err)
	}
	tried := []string{}
	err := p.Run(func(version string) error {
		if tried = append(tried, version); version == "3.0" {
			return broken
		}
		return nil
	})
	if err != nil || strings.Join(tried, ",") != "3.0,2.0" || p.Version() != "2.0" || !p.Status().UpdateAvailable {
		t.Fatalf("tried %v, uses %q, %v", tried, p.Version(), err)
	}
}

func TestAVersionThatDoesNotWorkIsNotUsed(t *testing.T) {
	p := releases(t, "v3.0", "tool.exe", "")
	p.put(t, "2.0")
	if err := p.Use("2.0", works); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("broken")
	if _, err := install(p, func() error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
	if p.Version() != "2.0" || p.has("3.0") {
		t.Fatalf("version = %q", p.Version())
	}
}

func TestADownloadThatWasAlteredIsNotInstalled(t *testing.T) {
	p := releases(t, "v3.0", "tool.exe", strings.Repeat("0", 64))
	if _, err := install(p, works); err == nil || p.Version() != "" || p.has("3.0") {
		t.Fatalf("installed %q, %v", p.Version(), err)
	}
}

func TestTheNotesCanNameTheRelease(t *testing.T) {
	p := releases(t, "v3.0", "tool.exe", "")
	p.Newest = func(notes string) string { return strings.TrimPrefix(notes, "see ") }
	if version, err := install(p, works); err != nil || version != "b7" {
		t.Fatalf("installed %q, %v", version, err)
	}
	p.GOOS = "plan9"
	if _, err := p.Check(context.Background()); err == nil || p.Supported() {
		t.Fatal("there is a release for every system")
	}
}

func TestAnInstallationTellsHowFarItIsAndCanBeCancelled(t *testing.T) {
	p := releases(t, "v3.0", "tool.exe", "")
	reached := make(chan struct{})
	begin := func(failure error) {
		t.Helper()
		if err := p.Install("model", func(ctx context.Context, installation *Installation) error {
			installation.Expect(30)
			installation.Part()(10)
			installation.Part()(5)
			reached <- struct{}{}
			if failure == nil {
				<-ctx.Done()
				return ctx.Err()
			}
			return failure
		}); err != nil {
			t.Fatal(err)
		}
		<-reached
	}
	ended := func() Status {
		for p.Status().Installation != nil {
			time.Sleep(time.Millisecond)
		}
		return p.Status()
	}
	begin(nil)
	if got := p.Status().Installation; got == nil || *got != (InstallationStatus{Item: "model", Done: 15, Total: 30}) || !p.Installing("model") || p.Installing("") {
		t.Fatalf("status = %+v", got)
	}
	if err := p.Install("", nil); err == nil {
		t.Fatal("two installations run at once")
	}
	p.Cancel()
	if got := ended(); got.Problem != "" {
		t.Fatalf("a cancelled one left a problem: %q", got.Problem)
	}
	begin(errors.New("broken"))
	if got := ended(); got.Problem != "broken" {
		t.Fatalf("problem = %q", got.Problem)
	}
}
