package domain

import (
	"strings"
	"testing"
)

func TestEverySpellingOfARemoteIsTheSameProject(t *testing.T) {
	for input, want := range map[string]string{
		"git@github.com:Foo/Bar.git":                    "https://github.com/foo/bar",
		"https://github.com/foo/bar":                    "https://github.com/foo/bar",
		"ssh://git@github.com/Foo/Bar.git":              "https://github.com/foo/bar",
		"https://user:secret@GitHub.com/Foo/Bar.git/":   "https://github.com/foo/bar",
		"git://github.com/Foo/Bar.git":                  "https://github.com/foo/bar",
		"https://github.com/Foo/Bar.GIT":                "https://github.com/foo/bar",
		"ssh://git@example.com:2222/Team/Repo.git":      "https://example.com:2222/team/repo",
		"github.com:Team/Repo.git":                      "https://github.com/team/repo",
		"https://dev.azure.com/org/My%20Project/_git/r": "https://dev.azure.com/org/my%20project/_git/r",
	} {
		if got, err := NormalizeGitRemote(input); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "   ", "/srv/git/repo.git", `C:\repos\repo`, "file:///srv/git/repo.git", "https://github.com", "https://github.com/", "ftp://github.com/foo/bar.git"} {
		if got, err := NormalizeGitRemote(input); err == nil {
			t.Errorf("%q was accepted as %q", input, got)
		}
	}
}

func TestAnEventKeepsOnlyDocumentedFieldsAndItsExactText(t *testing.T) {
	const raw = `{"event_id":"e","session_id":"s","parent_session_id":null,"ts":"2026-01-01T00:00:00Z","actor":"agent",
		"kind":"tool_call","payload":{"tool_call_id":"c","name":"bash","input":{"n":12345678901234567890,"t":"<a> & 日本語"},"secret":1},
		"meta":{"node_id":"n","host_os":"linux","project_id":null,"git_head":null}}`
	value, err := Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	event, err := ParseEvent(value)
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := Marshal(event.Payload)
	if want := `{"input":{"n":12345678901234567890,"t":"<a> & 日本語"},"kind":"other","name":"bash","tool_call_id":"c"}`; string(stored) != want {
		t.Fatalf("payload = %s", stored)
	}

	value.(Object)["payload"].(Object)["name"] = ""
	if _, err := ParseEvent(value); err == nil || !strings.Contains(err.Error(), "event.payload.name") {
		t.Fatalf("err = %v", err)
	}
}
