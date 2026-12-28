package project

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

// directory numbers projects as it creates them.
type directory struct{ projects []domain.Project }

func (d *directory) FindProjectByAlias(_ context.Context, alias string) (*domain.Project, error) {
	for _, project := range d.projects {
		if slices.Contains(project.Aliases, alias) {
			return &project, nil
		}
	}
	return nil, nil
}

func (d *directory) CreateProject(_ context.Context, name string, aliases []string) (*domain.Project, error) {
	project := domain.Project{ProjectID: fmt.Sprintf("p%d", len(d.projects)+1), Name: name, Aliases: aliases}
	d.projects = append(d.projects, project)
	return &project, nil
}

func (d *directory) ListProjects(context.Context) ([]domain.Project, error) { return d.projects, nil }

func newTestResolver(t *testing.T) *Resolver {
	t.Helper()
	return NewResolver(&directory{}, filepath.Join(t.TempDir(), "projects.json"))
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

// late hears of another node's project between the lookup and the creation.
type late struct{ directory }

func (l *late) CreateProject(_ context.Context, _ string, aliases []string) (*domain.Project, error) {
	l.projects = append(l.projects, domain.Project{ProjectID: "theirs", Aliases: aliases})
	return nil, domain.ProjectAliasConflict(aliases[0], "theirs")
}

func TestAProjectThatAppearsMeanwhileIsShared(t *testing.T) {
	r := NewResolver(&late{}, filepath.Join(t.TempDir(), "projects.json"))
	if id := resolve(t, r, clone(t)); id != "theirs" {
		t.Fatalf("project = %s, want theirs", id)
	}
}
