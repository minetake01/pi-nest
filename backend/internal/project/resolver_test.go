package project

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/hubclient"
)

// newTestResolver talks to a Hub that numbers projects as it creates them.
func newTestResolver(t *testing.T) *Resolver {
	t.Helper()
	projects := []hubclient.Project{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		switch {
		case r.URL.Path == "/api/projects/resolve":
			for _, project := range projects {
				for _, alias := range project.Aliases {
					if alias == r.URL.Query().Get("alias") {
						reply(map[string]any{"project": project})
						return
					}
				}
			}
			http.NotFound(w, r)
		case r.Method == http.MethodPost:
			var project hubclient.Project
			_ = json.NewDecoder(r.Body).Decode(&project)
			project.ProjectID = fmt.Sprintf("p%d", len(projects)+1)
			projects = append(projects, project)
			reply(map[string]any{"project": project})
		default:
			reply(map[string]any{"projects": projects})
		}
	}))
	t.Cleanup(server.Close)
	return NewResolver(hubclient.NewClient(server.URL, "token", server.Client()), filepath.Join(t.TempDir(), "projects.json"))
}

func clone(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init"}, {"remote", "add", "origin", "https://example.test/team/repo.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func resolve(t *testing.T, r *Resolver, dir string) string {
	t.Helper()
	id, _, err := r.Resolve(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return *id
}

func folders(t *testing.T, r *Resolver) map[string]string {
	t.Helper()
	known, err := r.Known()
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]string{}
	for _, entry := range known {
		if _, twice := result[entry.ProjectID]; twice {
			t.Fatalf("project %s has two folders", entry.ProjectID)
		}
		result[entry.ProjectID] = entry.LocalPath
	}
	return result
}

func TestSecondCloneSharesTheProjectButNotItsFolder(t *testing.T) {
	r := newTestResolver(t)
	first, second := clone(t), clone(t)
	id := resolve(t, r, first)
	if again := resolve(t, r, second); again != id {
		t.Fatalf("second clone is project %s, want %s", again, id)
	}
	if got := folders(t, r)[id]; got != first {
		t.Fatalf("folder = %s, want the first clone %s", got, first)
	}
}

func TestSetFolderReplacesAndClearFolderRemoves(t *testing.T) {
	r := newTestResolver(t)
	id := resolve(t, r, t.TempDir())
	moved := t.TempDir()
	if err := r.SetFolder(context.Background(), id, moved); err != nil {
		t.Fatal(err)
	}
	if got := folders(t, r); len(got) != 1 || got[id] != moved {
		t.Fatalf("folders = %v, want only %s", got, moved)
	}
	if again := resolve(t, r, moved); again != id {
		t.Fatalf("a folder without a remote is project %s, want the one it was set for %s", again, id)
	}
	if err := r.ClearFolder(id); err != nil {
		t.Fatal(err)
	}
	if got := folders(t, r); len(got) != 0 {
		t.Fatalf("folders after clearing = %v", got)
	}
}

func TestSetFolderRefusesWhatCannotBeAProjectsFolder(t *testing.T) {
	r := newTestResolver(t)
	taken := filepath.Join(t.TempDir(), "taken")
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	resolve(t, r, taken)
	other := resolve(t, r, t.TempDir())
	before := folders(t, r)
	for folder, want := range map[string]string{
		"relative/path":                      "absolute",
		filepath.Join(t.TempDir(), "absent"): "not a folder",
		taken:                                "already the folder of project taken",
	} {
		if err := r.SetFolder(context.Background(), other, folder); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("SetFolder(%q) = %v, want an error about %q", folder, err, want)
		}
	}
	if after := folders(t, r); after[other] != before[other] {
		t.Fatalf("a refused folder changed the stored one: %v", after)
	}
}

func TestDamagedMapIsReportedInsteadOfReplaced(t *testing.T) {
	r := newTestResolver(t)
	if err := os.WriteFile(r.mapPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Resolve(context.Background(), t.TempDir()); err == nil {
		t.Fatal("a damaged project map was ignored")
	}
}

func TestNormalizeGitRemote(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "git@github.com:Example/Repo.git", want: "https://github.com/example/repo", ok: true},
		{input: "https://user:pass@github.com/Example/Repo.git/", want: "https://github.com/example/repo", ok: true},
		{input: "ssh://git@gitlab.example.test:2222/group/sub/repo.git", want: "https://gitlab.example.test:2222/group/sub/repo", ok: true},
		{input: "ssh://git@github.com:22/Example/Repo", want: "https://github.com/example/repo", ok: true},
		{input: "C:/repos/repo", ok: false},
		{input: "file:///repos/repo", ok: false},
		{input: "", ok: false},
	}
	for _, test := range tests {
		got, ok := NormalizeGitRemote(test.input)
		if ok != test.ok || (ok && got != test.want) {
			t.Fatalf("NormalizeGitRemote(%q) = %q, %v; want %q, %v", test.input, got, ok, test.want, test.ok)
		}
	}
}
