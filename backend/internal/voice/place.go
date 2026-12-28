package voice

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	recentTexts  = 40
	readDocument = 64 << 10
)

// Place is where someone speaks, which says what they may speak of.
type Place struct {
	// Said is what was said in the session, the latest last.
	Said []string
	// Draft is what is written already and goes on with the speech.
	Draft string
	// Folder may be empty.
	Folder string
	// Names are known in the place.
	Names []string
}

// Read collects what Terms chooses from.
func (p Place) Read(ctx context.Context) (sources []Source, names, files []string) {
	names = append(names, p.Names...)
	said := p.Said[max(0, len(p.Said)-recentTexts):]
	for index, text := range said {
		// What was said ten texts ago counts half.
		sources = append(sources, Source{Text: text, Weight: 10 / float64(10+len(said)-1-index)})
	}
	if p.Folder != "" {
		for _, name := range []string{"README.md", "AGENTS.md"} {
			sources = append(sources, Source{Text: beginning(filepath.Join(p.Folder, name)), Weight: 0.1})
		}
		if files = trackedFiles(ctx, p.Folder); len(files) > 0 {
			names = append(names, filepath.Base(p.Folder))
		}
	}
	return append(sources, Source{Text: p.Draft, Weight: 1}), names, files
}

func beginning(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, readDocument))
	return strings.ToValidUTF8(string(data), "")
}

// trackedFiles is empty for a folder that is not under Git.
func trackedFiles(ctx context.Context, folder string) []string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "git", "-C", folder, "ls-files", "-z").Output()
	if err != nil {
		return nil
	}
	return strings.FieldsFunc(string(output), func(r rune) bool { return r == 0 })
}
