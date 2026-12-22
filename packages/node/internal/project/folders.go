package project

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type Folder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// FolderListing is one step of walking a node's folders. On Windows the empty
// path stands above the drives: it lists them and is no folder itself.
type FolderListing struct {
	Path    string   `json:"path"`
	Parent  *string  `json:"parent"`
	Folders []Folder `json:"folders"`
}

// ListFolders lists the folders inside path, or inside the home folder when
// path is nil.
func ListFolders(path *string) (*FolderListing, error) {
	if path == nil {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = &home
	}
	if *path == "" && runtime.GOOS == "windows" {
		return &FolderListing{Folders: drives()}, nil
	}
	if !filepath.IsAbs(*path) {
		return nil, fmt.Errorf("%s is not an absolute path", *path)
	}
	current := filepath.Clean(*path)
	entries, err := os.ReadDir(current)
	if err != nil {
		return nil, err
	}
	listing := &FolderListing{Path: current, Folders: []Folder{}}
	if parent := filepath.Dir(current); parent != current {
		listing.Parent = &parent
	} else if runtime.GOOS == "windows" {
		above := ""
		listing.Parent = &above
	}
	for _, entry := range entries {
		folder := Folder{Name: entry.Name(), Path: filepath.Join(current, entry.Name())}
		if entry.IsDir() || entersFolder(entry, folder.Path) {
			listing.Folders = append(listing.Folders, folder)
		}
	}
	// Dot folders are rarely a project, so they stand last.
	sort.SliceStable(listing.Folders, func(i, j int) bool {
		a, b := listing.Folders[i].Name, listing.Folders[j].Name
		if dotA, dotB := strings.HasPrefix(a, "."), strings.HasPrefix(b, "."); dotA != dotB {
			return dotB
		}
		return strings.ToLower(a) < strings.ToLower(b)
	})
	return listing, nil
}

// entersFolder tells whether a link leads into a folder. Windows keeps
// junctions in the home folder that nobody may open.
func entersFolder(entry os.DirEntry, path string) bool {
	if entry.Type().IsRegular() {
		return false
	}
	_, err := os.ReadDir(path)
	return err == nil
}

func drives() []Folder {
	found := []Folder{}
	for letter := 'A'; letter <= 'Z'; letter++ {
		root := string(letter) + ":\\"
		if _, err := os.Stat(root); err == nil {
			found = append(found, Folder{Name: root, Path: root})
		}
	}
	return found
}
