package project

import "testing"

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
