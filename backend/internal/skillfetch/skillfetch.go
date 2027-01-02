// Package skillfetch gets skills with the skills command of Vercel, the one that
// skills.sh shows as "npx skills add owner/repo". It runs only that program, with
// options that make it leave the files in a folder of ours and ask nothing.
package skillfetch

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/shell"
	"github.com/minetake01/pod-harness/backend/internal/skills"
	"github.com/minetake01/pod-harness/backend/internal/termtext"
)

// timeout is how long the command may take, with the download of itself.
const timeout = 5 * time.Minute

// Request is what a command asks for.
type Request struct {
	Source string
	// Skills and Exclude are names or patterns. Without Skills all are meant.
	Skills, Exclude []string
	FullDepth       bool
}

// runners are the words that can stand before "skills add".
var runners = []string{"$", "npx", "pnpx", "bunx", "npm", "pnpm", "yarn", "bun", "exec", "dlx", "x", "-y", "--yes", "--bun", "--"}

// ours are the options that say where and how to install, which is decided here.
var ours = []string{"-g", "--global", "-p", "--project", "-y", "--yes", "--copy", "--symlink", "-q", "--quiet", "--json",
	"--no-telemetry", "--no-lockfile", "--no-config", "--gitignore", "--no-gitignore", "--no-full-depth"}

var errForm = errors.New("「owner/repo」か「npx skills add owner/repo」の形で入力してください")

// Parse reads a command as it is copied from a page, or only its source.
func Parse(command string) (Request, error) {
	words, err := split(command)
	if err != nil {
		return Request{}, err
	}
	first := 0
	for first < len(words) && slices.Contains(runners, words[first]) {
		first++
	}
	if first < len(words) && (words[first] == "skills" || strings.HasPrefix(words[first], "skills@")) {
		if first+1 == len(words) || !slices.Contains([]string{"add", "a", "install", "i"}, words[first+1]) {
			return Request{}, errForm
		}
		words = words[first+2:]
	} else if first > 0 {
		return Request{}, errForm
	}

	var request Request
	for len(words) > 0 {
		word := words[0]
		words = words[1:]
		if !strings.HasPrefix(word, "-") {
			if request.Source != "" {
				return Request{}, fmt.Errorf("取得元は 1 つだけ指定できます（%s と %s があります）", request.Source, word)
			}
			request.Source = word
			continue
		}
		option, value, inline := strings.Cut(word, "=")
		// The values of an option go on up to the next option.
		values := func() []string {
			if inline {
				return []string{value}
			}
			end := slices.IndexFunc(words, func(word string) bool { return strings.HasPrefix(word, "-") })
			if end < 0 {
				end = len(words)
			}
			taken := words[:end]
			words = words[end:]
			return taken
		}
		switch {
		case option == "-s" || option == "--skill":
			request.Skills = append(request.Skills, values()...)
		case option == "--exclude":
			request.Exclude = append(request.Exclude, values()...)
		case option == "-a" || option == "--agent":
			values()
		case option == "--all":
			request.Skills = []string{"*"}
		case option == "--full-depth":
			request.FullDepth = true
		case !slices.Contains(ours, option):
			return Request{}, fmt.Errorf("オプション %s には対応していません", option)
		}
	}
	if request.Source == "" {
		return Request{}, errForm
	}
	return request, nil
}

// split takes a command apart. What is left has no quotes and no control
// characters, so that every shell takes it literally between single quotes.
func split(command string) ([]string, error) {
	var words []string
	var word strings.Builder
	var quote rune
	started := false
	end := func() {
		if started {
			words = append(words, word.String())
		}
		word.Reset()
		started = false
	}
	for _, r := range command {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '\'' || r == '"'):
			quote, started = r, true
		case quote == 0 && unicode.IsSpace(r):
			end()
		case unicode.IsControl(r) || strings.ContainsRune("'\"‘’‚‛“”„", r):
			return nil, fmt.Errorf("コマンドに使えない文字 %q があります", r)
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, errors.New("コマンドの引用符が閉じていません")
	}
	end()
	return words, nil
}

var plain = regexp.MustCompile(`^[A-Za-z0-9@%_+=:,./#~-]+$`)

// Only is the command that gets one of the skills again.
func (r Request) Only(name string) string {
	words := []string{"npx", "skills", "add", r.Source}
	if r.FullDepth {
		words = append(words, "--full-depth")
	}
	words = append(words, "--skill", name)
	for index, word := range words {
		if !plain.MatchString(word) {
			words[index] = `"` + word + `"`
		}
	}
	return strings.Join(words, " ")
}

func (r Request) arguments() []string {
	arguments := []string{"--yes", "skills@latest", "add", r.Source}
	if len(r.Skills) > 0 {
		arguments = append(append(arguments, "--skill"), r.Skills...)
	}
	if len(r.Exclude) > 0 {
		arguments = append(append(arguments, "--exclude"), r.Exclude...)
	}
	if r.FullDepth {
		arguments = append(arguments, "--full-depth")
	}
	// "universal" is the agent whose skills are in .agents/skills. The settings
	// of this PC could name another place.
	return append(arguments, "--agent", "universal", "--copy", "--yes", "--no-config")
}

// npx is replaced in tests.
var npx = func(ctx context.Context, folder string, arguments []string) ([]byte, error) {
	command := "npx"
	for _, argument := range arguments {
		command += " '" + argument + "'"
	}
	return shell.Run(ctx, shell.For(domain.HostOS(runtime.GOOS)), folder, command, "DISABLE_TELEMETRY=1")
}

// Fetch puts the skills into the empty folder and returns them by name.
func Fetch(ctx context.Context, request Request, folder string) ([]skills.Skill, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output, err := npx(ctx, folder, request.arguments())
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("スキルの取得が %d 分で終わりませんでした", int(timeout.Minutes()))
	}
	if err != nil {
		if _, missing := exec.LookPath("npx"); missing != nil {
			return nil, errors.New("npx が見つかりません。この PC に Node.js をインストールしてください")
		}
		return nil, fmt.Errorf("スキルを取得できませんでした: %s", reason(output, err))
	}
	found := skills.LoadDir(filepath.Join(folder, ".agents", "skills"), "")
	if len(found) == 0 {
		return nil, errors.New("取得元にスキルがありませんでした")
	}
	return found, nil
}

// reason is what the command said from its first error on, without the frame it
// draws around that.
func reason(output []byte, err error) string {
	var said []string
	failed := false
	all := strings.Split(termtext.Clean(output), "\n")
	for _, line := range all {
		failed = failed || strings.HasPrefix(line, "x  ") || strings.HasPrefix(line, "■  ")
		if !failed {
			continue
		}
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(line, "x  "), "■|│└—╰▶ "))
		if line != "" && line != "Installation failed" && line != "Canceled" {
			said = append(said, line)
		}
	}
	if len(said) == 0 {
		said = all[max(0, len(all)-15):]
	}
	if text := strings.TrimSpace(strings.Join(said, "\n")); text != "" {
		return text
	}
	return err.Error()
}
