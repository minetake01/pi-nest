// Package liveoutput shows people what running commands write. A command writes to
// a file, which outlives the call that started it; the file is read as it grows
// and told on in pieces. None of this is recorded: the result of the call is.
package liveoutput

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/termtext"
)

const (
	interval = 200 * time.Millisecond
	// step is how much is read at once. Of a command that writes faster, only the
	// end is shown, so that a slow connection is not flooded.
	step = 16 << 10
	// keep is how much is there for whoever comes later.
	keep = 32 << 10
	// width bounds the last line, which is sent whole every time.
	width = 4096
)

// Piece continues the output of one call.
type Piece struct {
	SessionID  string `json:"session_id"`
	Kind       string `json:"kind"`
	ToolCallID string `json:"tool_call_id"`
	// Seq counts the pieces of a call. A piece follows the one before it, unless
	// Reset says that it takes the place of everything so far.
	Seq   int  `json:"seq"`
	Reset bool `json:"reset,omitempty"`
	// Text are the lines that were completed.
	Text string `json:"text"`
	// Line is the last line as it stands, and replaces the one before.
	Line string `json:"line"`
	// Ended says that the command wrote its last.
	Ended bool `json:"ended,omitempty"`
}

// Board has the output of the commands that run now.
type Board struct {
	tell func(Piece)
	// mu also covers the telling, so that whoever is shown the output misses and
	// repeats nothing.
	mu      sync.Mutex
	outputs map[*output]bool
}

type output struct {
	sessionID, callID string
	offset            int64
	cleaner           termtext.Cleaner
	seq               int
	text, line        string
}

// New makes a board. tell must not wait, nor call the board.
func New(tell func(Piece)) *Board {
	return &Board{tell: tell, outputs: map[*output]bool{}}
}

// Watch follows the file a command writes to until stop is called, once. The file
// is closed when stop returns, as Windows does not move an open one.
func (b *Board) Watch(sessionID, callID, path string) (stop func()) {
	end, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		b.follow(&output{sessionID: sessionID, callID: callID, cleaner: termtext.Cleaner{Width: width}}, path, end)
	}()
	return func() {
		close(end)
		<-ended
	}
}

func (b *Board) follow(o *output, path string, end <-chan struct{}) {
	defer b.end(o)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var file *os.File
	for {
		select {
		case <-end:
			return
		case <-ticker.C:
		}
		if file == nil {
			var err error
			if file, err = os.Open(path); err != nil {
				return
			}
			defer file.Close()
		}
		piece, skipped := o.read(file)
		if len(piece) > 0 {
			b.add(o, piece, skipped)
		}
	}
}

// read returns what was written since the last time, or the end of it.
func (o *output) read(file *os.File) (piece []byte, skipped bool) {
	info, err := file.Stat()
	if err != nil || info.Size() <= o.offset {
		return nil, false
	}
	if info.Size()-o.offset > step {
		o.offset, skipped = info.Size()-step, true
	}
	piece = make([]byte, info.Size()-o.offset)
	// What cannot be read now is read the next time.
	read, _ := file.ReadAt(piece, o.offset)
	o.offset += int64(read)
	return piece[:read], skipped
}

func (b *Board) add(o *output, written []byte, skipped bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := ""
	if skipped {
		o.cleaner, o.text = termtext.Cleaner{Width: width}, ""
		text, written = "…\n", termtext.FromMiddle(written)
	}
	text += o.cleaner.Write(written)
	line := o.cleaner.Line()
	if text == "" && line == o.line {
		return
	}
	o.text, o.line = lastLines(o.text+text), line
	if len(text) > keep {
		text, skipped = o.text, true
	}
	o.seq++
	b.outputs[o] = true
	piece := o.piece()
	piece.Text, piece.Reset = text, skipped || o.seq == 1
	b.tell(piece)
}

func (b *Board) end(o *output) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.outputs[o] {
		return
	}
	delete(b.outputs, o)
	o.seq++
	piece := o.piece()
	piece.Text, piece.Ended = "", true
	b.tell(piece)
}

// Show tells the output so far of what runs in a session. What tell of the board
// gets from then on continues it.
func (b *Board) Show(sessionID string, tell func(Piece)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for o := range b.outputs {
		if o.sessionID == sessionID {
			piece := o.piece()
			piece.Reset = true
			tell(piece)
		}
	}
}

func (o *output) piece() Piece {
	return Piece{SessionID: o.sessionID, Kind: "tool_output", ToolCallID: o.callID, Seq: o.seq, Text: o.text, Line: o.line}
}

func lastLines(text string) string {
	if len(text) <= keep {
		return text
	}
	// No line is as long as what is kept.
	_, rest, _ := strings.Cut(text[len(text)-keep:], "\n")
	return rest
}
