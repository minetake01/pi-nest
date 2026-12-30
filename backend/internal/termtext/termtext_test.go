package termtext

import (
	"strings"
	"testing"
)

var outputs = map[string]struct{ written, want string }{
	"plain":                       {"one\ntwo", "one\ntwo"},
	"windows line breaks":         {"one\r\ntwo\r\n", "one\ntwo\n"},
	"colors":                      {"\x1b[31;1mError: \x1b[0mbad\x1b[38;5;12m!\x1b[m", "Error: bad!"},
	"progress":                    {"10%\r50%\r100%\ndone", "100%\ndone"},
	"a shorter text over another": {"abcdef\rxy", "xycdef"},
	"erased by blanks":            {"working\r       \r", ""},
	"blanks nobody wrote over":    {"a  \nb", "a  \nb"},
	"erased to the end":           {"working\r\x1b[Kok", "ok"},
	"erased to the cursor":        {"abc\x1b[2D\x1b[1Kx", " xc"},
	"erased whole":                {"working\x1b[2K\x1b[1Gok", "ok"},
	"backspace":                   {"|\b/\b-\b \bok", "ok"},
	"to a column":                 {"abc\x1b[6Gd\x1b[2Ce", "abc  d  e"},
	"far right":                   {strings.Repeat("\x1b[99999999999C\x1b[999C", 50) + "x", strings.Repeat(" ", edge) + "x"},
	"other rows":                  {"one\ntwo\x1b[1A\x1b[2Kthree\n\x1b[H\x1b[2Jfour", "one\ntwo\nthree\nfour"},
	"title":                       {"\x1b]0;title\ahello", "hello"},
	"link":                        {"\x1b]8;;https://example.com\x1b\\text\x1b]8;;\x1b\\.", "text."},
	"clipboard":                   {"a\x1b]52;c;aGk=\x1b\\b", "ab"},
	"a string that never ends":    {"a\x1b]0;title\nb", "a\nb"},
	"private modes":               {"\x1b[?25l\x1b[?1049hhi\x1b[?25h", "hi"},
	"character sets":              {"\x1b(Bhi\x1b7\x1b8\x1b=", "hi"},
	"other control characters":    {"a\x00\a\x7f\u009bb\tc", "ab\tc"},
	"japanese":                    {"処理中 10%\r処理中 50%\n完了🎉", "処理中 50%\n完了🎉"},
	"not UTF-8":                   {"a\xffb", "a\ufffdb"},
	"an unfinished sequence":      {"a\x1b[3", "a"},
}

func TestOutputBecomesPlainText(t *testing.T) {
	for name, output := range outputs {
		if got := Clean([]byte(output.written)); got != output.want {
			t.Errorf("%s: got %q, want %q", name, got, output.want)
		}
	}
}

func TestAPieceCanEndAnywhere(t *testing.T) {
	for name, output := range outputs {
		for cut := range len(output.written) {
			var cleaner Cleaner
			got := cleaner.Write([]byte(output.written[:cut])) + cleaner.Write([]byte(output.written[cut:])) + cleaner.Line()
			if got != output.want {
				t.Errorf("%s, cut at %d: got %q, want %q", name, cut, got, output.want)
			}
		}
		var cleaner Cleaner
		got := ""
		for index := range len(output.written) {
			got += cleaner.Write([]byte{output.written[index]})
		}
		if got += cleaner.Line(); got != output.want {
			t.Errorf("%s, byte by byte: got %q, want %q", name, got, output.want)
		}
	}
}

func TestALongLineIsBroken(t *testing.T) {
	cleaner := Cleaner{Width: 4}
	if done := cleaner.Write([]byte("abcdefghij\rk")); done != "abcd\nefgh\n" || cleaner.Line() != "kj" {
		t.Fatalf("done %q, line %q", done, cleaner.Line())
	}
}

func TestATailBeginsWhereItCanBeRead(t *testing.T) {
	for _, test := range []struct {
		output string
		limit  int64
		want   string
	}{
		{"short", 100, "short"},
		// The cut is within the sequence for a color.
		{"\x1b[31mred\x1b[0m\n" + strings.Repeat("x", 90) + "\n", 100, strings.Repeat("x", 90) + "\n"},
		{strings.Repeat("あ", 10), 10, "あああ"},
		// The next line is too far to give up what comes before it.
		{strings.Repeat("y", 200) + "\nz", 50, strings.Repeat("y", 48) + "\nz"},
	} {
		got, err := ReadTail(strings.NewReader(test.output), int64(len(test.output)), test.limit)
		if err != nil || got != test.want {
			t.Errorf("the last %d bytes of %q: got %q, %v", test.limit, test.output, got, err)
		}
	}
}
