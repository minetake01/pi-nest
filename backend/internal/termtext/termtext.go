// Package termtext turns what a program wrote for a terminal into plain text.
// It follows what happens within a line, so that a progress display leaves its
// last state, and drops the rest: colors, titles, links and whole screens.
package termtext

import (
	"bytes"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	escape = '\x1b'
	// edge is how far right a control sequence can move the cursor. The text
	// itself can go further.
	edge = 300
)

type state int

const (
	inText state = iota
	inEscape
	// inControl is a sequence such as the one for a color, up to its last letter.
	inControl
	// inString is a text for the terminal itself, such as a title.
	inString
)

// Cleaner reads output piece by piece. A piece can end anywhere, also within a
// character or a control sequence.
type Cleaner struct {
	// Width breaks longer lines, as the edge of a terminal does. Zero breaks none.
	Width int

	line   []rune
	column int
	// rewritten says that something was written over, where blanks erase.
	rewritten bool
	state     state
	params    []byte
	// partial is the beginning of a character whose rest has not come.
	partial []byte
}

// Write returns the lines that the piece completed, each with its line break.
func (c *Cleaner) Write(piece []byte) string {
	var done strings.Builder
	if len(c.partial) > 0 {
		piece = append(c.partial, piece...)
		c.partial = nil
	}
	for len(piece) > 0 {
		if !utf8.FullRune(piece) {
			c.partial = slices.Clone(piece)
			break
		}
		r, size := utf8.DecodeRune(piece)
		piece = piece[size:]
		c.take(r, &done)
	}
	return done.String()
}

// Line is the last line as it stands: more can follow or replace it.
func (c *Cleaner) Line() string {
	line := string(c.line)
	if c.rewritten {
		line = strings.TrimRight(line, " ")
	}
	return line
}

func (c *Cleaner) take(r rune, done *strings.Builder) {
	switch c.state {
	case inEscape:
		switch {
		case r == '[':
			c.state, c.params = inControl, c.params[:0]
		case strings.ContainsRune("]PX^_", r):
			c.state = inString
		case r >= ' ' && r <= '/':
			// More of the sequence follows.
		case r >= '0' && r <= '~':
			c.state = inText
		default:
			c.state = inText
			c.write(r, done)
		}
	case inControl:
		switch {
		case r >= ' ' && r <= '?':
			c.params = append(c.params, byte(r))
		case r >= '@' && r <= '~':
			c.state = inText
			c.control(r, done)
		default:
			c.state = inText
			c.write(r, done)
		}
	case inString:
		switch r {
		case '\a', '\x18', '\x1a':
			c.state = inText
		case escape:
			// Its end is an escape sequence of its own.
			c.state = inEscape
		case '\n':
			// A string that never ends must not swallow the rest.
			c.state = inText
			c.write(r, done)
		}
	default:
		c.write(r, done)
	}
}

func (c *Cleaner) write(r rune, done *strings.Builder) {
	switch {
	case r == '\n':
		c.end(done)
	case r == '\r':
		c.column = 0
	case r == '\b':
		c.column = max(c.column-1, 0)
	case r == escape:
		c.state = inEscape
	case r == '\t' || !unicode.IsControl(r):
		if c.Width > 0 && c.column >= c.Width {
			c.end(done)
		}
		for len(c.line) < c.column {
			c.line = append(c.line, ' ')
		}
		if c.column < len(c.line) {
			c.line[c.column] = r
			c.rewritten = true
		} else {
			c.line = append(c.line, r)
		}
		c.column++
	}
}

func (c *Cleaner) end(done *strings.Builder) {
	done.WriteString(c.Line())
	done.WriteByte('\n')
	c.line, c.column, c.rewritten = c.line[:0], 0, false
}

func (c *Cleaner) control(final rune, done *strings.Builder) {
	first, _, _ := strings.Cut(string(c.params), ";")
	number := 0
	if first != "" {
		var err error
		if number, err = strconv.Atoi(first); err != nil {
			// A private one, such as hiding the cursor.
			return
		}
	}
	count := min(max(number, 1), edge)
	switch final {
	case 'K', 'J':
		switch {
		case number == 0:
			c.line = c.line[:min(c.column, len(c.line))]
		case final == 'K' && number == 1:
			for index := range min(c.column+1, len(c.line)) {
				c.line[index] = ' '
			}
			c.rewritten = true
		case final == 'K' && number == 2:
			c.line = c.line[:0]
		}
	case 'G':
		c.column = count - 1
	case 'C':
		c.column = max(c.column, min(c.column+count, edge))
	case 'D':
		c.column = max(c.column-count, 0)
	case 'A', 'B', 'E', 'F', 'H', 'd', 'f':
		// Other rows are not kept, so what goes there continues below.
		if len(c.line) > 0 {
			c.end(done)
		}
		c.column = 0
	}
}

// Clean is the plain text of a whole output.
func Clean(output []byte) string {
	var cleaner Cleaner
	return cleaner.Write(output) + cleaner.Line()
}

// FromMiddle drops the beginning of a piece that was cut out of an output, up to
// where it can be read: the next line if that is near, or else the next character.
func FromMiddle(piece []byte) []byte {
	if index := bytes.IndexByte(piece[:min(len(piece)/8, 4096)], '\n'); index >= 0 {
		return piece[index+1:]
	}
	for cut := 0; cut < utf8.UTFMax-1 && len(piece) > 0 && !utf8.RuneStart(piece[0]); cut++ {
		piece = piece[1:]
	}
	return piece
}

// ReadTail is the plain text of the last bytes of an output of that size.
func ReadTail(output io.ReaderAt, size, limit int64) (string, error) {
	from := max(size-limit, 0)
	data := make([]byte, size-from)
	read, err := output.ReadAt(data, from)
	if err != nil && err != io.EOF {
		return "", err
	}
	data = data[:read]
	if from > 0 {
		data = FromMiddle(data)
	}
	return Clean(data), nil
}
