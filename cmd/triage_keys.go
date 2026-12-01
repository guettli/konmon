package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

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
		// Killed while waiting for a key (a closed terminal, kill): leave
		// the terminal usable. Ctrl-C is a key in raw mode, not a signal.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGHUP)
		done := make(chan struct{})
		go func() {
			select {
			case s := <-sig:
				_ = term.Restore(fd, old)
				code := 1
				if n, ok := s.(syscall.Signal); ok {
					code = 128 + int(n)
				}
				os.Exit(code)
			case <-done:
			}
		}()
		b, err := buf.ReadByte()
		signal.Stop(sig)
		close(done)
		if rerr := term.Restore(fd, old); rerr != nil && err == nil {
			err = rerr
		}
		return b, err
	}
}

// Control keys in raw mode.
const (
	keyCtrlC = 0x03
	keyCtrlD = 0x04
)

// key prints the prompt and returns one key. On a terminal it is read
// without Enter (raw mode only while reading, so the output stays as it
// is). Enter is no answer: after the habit "3 Enter" it must not skip
// the next group. Ctrl-C and Ctrl-D quit. Without a terminal (a pipe) it
// reads a line like ask.
func (t *triageSession) key(prompt string) (string, error) {
	if t.rawKey == nil {
		return t.ask(prompt)
	}
	t.printf("%s", prompt)
	for {
		b, err := t.rawKey()
		if errors.Is(err, io.EOF) {
			t.printf("\n")
			return "", errQuit
		}
		if err != nil {
			t.printf("\n")
			return "", fmt.Errorf("reading a key: %w", err)
		}
		// One read is one key: drop the rest of an arrow key (ESC [ A), of a
		// UTF-8 character, or of something pasted, so it is not taken as
		// answers.
		_, _ = t.in.Discard(t.in.Buffered())
		switch {
		case b == '\r' || b == '\n':
			continue
		case b == keyCtrlC || b == keyCtrlD:
			t.printf("\n")
			return "", errQuit
		case b == ' ':
			t.printf("\n")
			return "", nil
		case b >= 0x80 || b < ' ' || b == 0x7f:
			t.printf("\n")
			return "\x1b", nil
		}
		t.printf("%c\n", b)
		return string(b), nil
	}
}

// shown is how a key is shown in "Unknown answer".
func shown(key string) string {
	if key == "\x1b" {
		return "that key"
	}
	return `"` + strings.ReplaceAll(key, `"`, `\"`) + `"`
}
