package liveoutput

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type watched struct {
	*testing.T
	board  *Board
	path   string
	file   *os.File
	pieces chan Piece
	stop   func()
}

func watch(t *testing.T) *watched {
	t.Helper()
	w := &watched{T: t, path: filepath.Join(t.TempDir(), "output"), pieces: make(chan Piece, 100)}
	var err error
	if w.file, err = os.Create(w.path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.file.Close() })
	w.board = New(func(piece Piece) { w.pieces <- piece })
	w.stop = w.board.Watch("s", "c", w.path)
	return w
}

func (w *watched) write(text string) {
	w.Helper()
	if _, err := w.file.WriteString(text); err != nil {
		w.Fatal(err)
	}
}

func (w *watched) next() Piece {
	w.Helper()
	select {
	case piece := <-w.pieces:
		return piece
	case <-time.After(10 * time.Second):
		w.Fatal("nothing was told")
		return Piece{}
	}
}

func (w *watched) shown() (pieces []Piece) {
	w.board.Show("other", func(Piece) { w.Error("another session is shown the output") })
	w.board.Show("s", func(piece Piece) { pieces = append(pieces, piece) })
	return pieces
}

func TestOutputIsToldWhileItIsWritten(t *testing.T) {
	w := watch(t)
	if shown := w.shown(); len(shown) != 0 {
		t.Fatalf("shown before anything was written: %+v", shown)
	}
	w.write("\x1b[32mone\x1b[0m\n10%")
	if got, want := w.next(), (Piece{SessionID: "s", Kind: "tool_output", ToolCallID: "c", Seq: 1, Reset: true, Text: "one\n", Line: "10%"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	w.write("\r50%")
	if got := w.next(); got.Seq != 2 || got.Reset || got.Text != "" || got.Line != "50%" {
		t.Fatalf("got %+v", got)
	}
	if shown := w.shown(); len(shown) != 1 || !shown[0].Reset || shown[0].Seq != 2 || shown[0].Text != "one\n" || shown[0].Line != "50%" {
		t.Fatalf("shown %+v", shown)
	}
	w.write("\r100%\n")
	if got := w.next(); got.Seq != 3 || got.Text != "100%\n" || got.Line != "" {
		t.Fatalf("got %+v", got)
	}
	w.stop()
	if got := w.next(); got.Seq != 4 || !got.Ended || got.Text != "" {
		t.Fatalf("got %+v", got)
	}
	if shown := w.shown(); len(shown) != 0 {
		t.Fatalf("shown after the end: %+v", shown)
	}
	// Nobody has the file open any more.
	_ = w.file.Close()
	if err := os.Rename(w.path, w.path+"-moved"); err != nil {
		t.Fatal(err)
	}
}

func TestOfMuchOutputOnlyTheEndIsTold(t *testing.T) {
	w := watch(t)
	defer w.stop()
	w.write("first\n")
	w.next()
	w.write(strings.Repeat("0123456789\n", 100_000) + "last\n")
	var got Piece
	for !strings.HasSuffix(got.Text, "last\n") {
		if got = w.next(); len(got.Text) > step+10 {
			t.Fatalf("%d bytes were told at once", len(got.Text))
		}
	}
	shown := w.shown()
	if len(shown) != 1 || len(shown[0].Text) > keep || strings.Contains(shown[0].Text, "first") || !strings.HasPrefix(shown[0].Text, "…\n0123456789\n") {
		t.Fatalf("shown %d outputs", len(shown))
	}
}

func TestACommandWithoutOutputIsNotShown(t *testing.T) {
	w := watch(t)
	time.Sleep(2 * interval)
	w.stop()
	if len(w.pieces) != 0 {
		t.Fatalf("told %+v", <-w.pieces)
	}
}

func TestWhatIsKeptBeginsWithALine(t *testing.T) {
	if got := lastLines(strings.Repeat("0123456789\n", 5000)); len(got) > keep || !strings.HasPrefix(got, "0123456789\n") {
		t.Fatalf("%d bytes are kept, from %q", len(got), got[:12])
	}
}
