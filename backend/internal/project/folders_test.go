package project

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestListFoldersWalksDownAndBackUp(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".cache", "beta", "Alpha"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	listing, err := ListFolders(&root)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, folder := range listing.Folders {
		names = append(names, folder.Name)
	}
	if len(names) != 3 || names[0] != "Alpha" || names[1] != "beta" || names[2] != ".cache" {
		t.Fatalf("folders = %v", names)
	}
	inside, err := ListFolders(&listing.Folders[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if inside.Parent == nil || *inside.Parent != listing.Path || len(inside.Folders) != 0 {
		t.Fatalf("inside = %+v, want an empty folder under %s", inside, listing.Path)
	}
}

func TestListFoldersEndsAtTheTop(t *testing.T) {
	top := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	listing, err := ListFolders(&top)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if listing.Parent != nil {
			t.Fatalf("parent of / = %q", *listing.Parent)
		}
		return
	}
	if listing.Parent == nil || *listing.Parent != "" {
		t.Fatalf("a drive should lead up to the list of drives, got %v", listing.Parent)
	}
	above, err := ListFolders(listing.Parent)
	if err != nil {
		t.Fatal(err)
	}
	if above.Parent != nil || len(above.Folders) == 0 {
		t.Fatalf("drives = %+v", above)
	}
}
