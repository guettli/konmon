package cmd

import (
	"bufio"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// rawKeys returns a reader of single keys if in is a terminal, or nil:
// then the answers are lines.
func rawKeys(in io.Reader, buf *bufio.Reader) func() (byte, error) {
	f, ok := in.(*os.File)
	if !ok {
		return nil
	}
	fd := int(f.Fd())
	if !term.IsTerminal(fd) {
		return nil
	}
	return func() (byte, error) {
		// Raw mode only while reading, so the output stays as it is.
		old, err := term.MakeRaw(fd)
		if err != nil {
			return 0, err
		}
		b, err := buf.ReadByte()
		if rerr := term.Restore(fd, old); rerr != nil && err == nil {
			err = rerr
		}
		return b, err
	}
}

// Control keys in raw mode.
const (
	keyCtrlC  = 0x03
	keyCtrlD  = 0x04
	keyEscape = 0x1b
)

// key prints the prompt and returns one key. On a terminal it is read
// without Enter (raw mode only while reading, so the output stays as it
// is); Enter and space are "", Ctrl-C and Ctrl-D quit. Without a terminal
// (a pipe) it reads a line like ask.
func (t *triageSession) key(prompt string) (string, error) {
	if t.rawKey == nil {
		return t.ask(prompt)
	}
	t.printf("%s", prompt)
	b, err := t.rawKey()
	if err != nil {
		t.printf("\n")
		return "", errQuit
	}
	switch {
	case b == keyCtrlC || b == keyCtrlD:
		t.printf("\n")
		return "", errQuit
	case b == '\r' || b == '\n' || b == ' ':
		t.printf("\n")
		return "", nil
	case b == keyEscape || b >= 0x80 || b < ' ':
		t.skipRest(b)
		t.printf("\n")
		return "\x1b", nil
	}
	t.printf("%c\n", b)
	return string(b), nil
}

// skipRest drops the rest of the bytes of a key which starts with b (an
// arrow key ESC [ A, a UTF-8 character), so they are not taken as answers.
// Only bytes which already arrived: a key typed after it is kept.
func (t *triageSession) skipRest(b byte) {
	next := func() (byte, bool) {
		if t.in.Buffered() == 0 {
			return 0, false
		}
		c, err := t.in.ReadByte()
		return c, err == nil
	}
	switch {
	case b == keyEscape:
		c, ok := next()
		if !ok || (c != '[' && c != 'O') {
			return
		}
		// CSI or SS3: parameters, then a final byte @ to ~.
		for {
			c, ok := next()
			if !ok || (c >= 0x40 && c <= 0x7e) {
				return
			}
		}
	case b >= 0xc0: // the first byte of UTF-8: drop its continuation bytes
		for {
			c, err := t.in.Peek(1)
			if err != nil || t.in.Buffered() == 0 || c[0]&0xc0 != 0x80 {
				return
			}
			_, _ = t.in.ReadByte()
		}
	}
}

// shown is how a key is shown in "Unknown answer".
func shown(key string) string {
	if key == "\x1b" {
		return "that key"
	}
	return `"` + strings.ReplaceAll(key, `"`, `\"`) + `"`
}
