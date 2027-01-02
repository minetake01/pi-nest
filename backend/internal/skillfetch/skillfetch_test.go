package skillfetch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestACommandIsReadAsItIsCopied(t *testing.T) {
	for command, want := range map[string]Request{
		"npx skills add owner/repo":                                     {Source: "owner/repo"},
		"$ npx -y skills@latest add owner/repo -g -y":                   {Source: "owner/repo"},
		"pnpm dlx skills add https://github.com/owner/repo":             {Source: "https://github.com/owner/repo"},
		"bunx skills i owner/repo@one":                                  {Source: "owner/repo@one"},
		"owner/repo":                                                    {Source: "owner/repo"},
		"owner/repo --skill one":                                        {Source: "owner/repo", Skills: []string{"one"}},
		"npx skills add owner/repo --skill one two -a claude-code -s x": {Source: "owner/repo", Skills: []string{"one", "two", "x"}},
		`npx skills add owner/repo --skill="My Skill" --exclude 'a*'`:   {Source: "owner/repo", Skills: []string{"My Skill"}, Exclude: []string{"a*"}},
		"npx skills add owner/repo --all --full-depth":                  {Source: "owner/repo", Skills: []string{"*"}, FullDepth: true},
		`npx skills add "C:\my skills"`:                                 {Source: `C:\my skills`},
	} {
		if got, err := Parse(command); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, %v", command, got, err)
		}
	}
}

func TestOnlyTheSkillsCommandIsTaken(t *testing.T) {
	for _, command := range []string{
		"", "npx", "npx skills", "npx skills add", "npx skills remove one", "npx other add owner/repo",
		"npx skills add owner/repo && del x", "npx skills add a/b c/d", "npx skills add owner/repo --unknown",
		`npx skills add "owner/repo`, `npx skills add "it's"`, "npx skills add a’b", "npx skills add a\x00b",
	} {
		if got, err := Parse(command); err == nil {
			t.Errorf("%q was taken as %+v", command, got)
		}
	}
}

func TestTheCommandForOneSkillCanBeReadAgain(t *testing.T) {
	request := Request{Source: `C:\my skills`, Skills: []string{"*"}, FullDepth: true}
	want := Request{Source: request.Source, Skills: []string{"My Skill"}, FullDepth: true}
	if got, err := Parse(request.Only("My Skill")); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %+v, %v", request.Only("My Skill"), got, err)
	}
	if got := (Request{Source: "owner/repo"}).Only("one"); got != "npx skills add owner/repo --skill one" {
		t.Errorf("command = %s", got)
	}
}

func fake(t *testing.T, run func(folder string, arguments []string) ([]byte, error)) {
	t.Helper()
	before := npx
	npx = func(_ context.Context, folder string, arguments []string) ([]byte, error) {
		return run(folder, arguments)
	}
	t.Cleanup(func() { npx = before })
}

func TestEverySkillThatCameIsFound(t *testing.T) {
	fake(t, func(folder string, arguments []string) ([]byte, error) {
		if !slices.Contains(arguments, "owner/repo") || !slices.Contains(arguments, "--copy") {
			t.Errorf("arguments = %q", arguments)
		}
		for _, name := range []string{"two", "one"} {
			dir := filepath.Join(folder, ".agents", "skills", name)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: about "+name+"\n---\n"), 0o600); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	found, err := Fetch(context.Background(), Request{Source: "owner/repo"}, t.TempDir())
	if err != nil || len(found) != 2 || found[0].Name != "one" || found[1].Description != "about two" {
		t.Fatalf("found = %+v, %v", found, err)
	}
}

func TestNoSkillIsAnError(t *testing.T) {
	fake(t, func(string, []string) ([]byte, error) { return nil, nil })
	if _, err := Fetch(context.Background(), Request{Source: "owner/repo"}, t.TempDir()); err == nil {
		t.Fatal("nothing came, and nobody said so")
	}
}

func TestTheReasonOfAFailureIsTakenOutOfItsFrame(t *testing.T) {
	output := "███ banner\n\nT   skills \n|\no  Found 2 skills\n|\nx  No matching skills found for: nope\n|  ╰▶ fix: Available skills:\n|    - one\n|\n—  Installation failed\n\nx  Canceled\n"
	if got, want := reason([]byte(output), errors.New("exit 1")), "No matching skills found for: nope\nfix: Available skills:\n- one"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := reason([]byte("npm error 404\n"), errors.New("exit 1")); !strings.Contains(got, "npm error 404") {
		t.Errorf("got %q", got)
	}
	if got := reason(nil, errors.New("exit 1")); got != "exit 1" {
		t.Errorf("got %q", got)
	}
}
