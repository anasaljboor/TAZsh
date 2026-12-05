package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"golang.org/x/term"

	"github.com/anasaljboor/tazsh/internal/sshx"
)

// errNotInteractive means there is no terminal to ask on.
var errNotInteractive = sshx.ErrNotInteractive

// termPrompter asks on a terminal: the question goes to out, the answer comes from in.
type termPrompter struct {
	in  *os.File
	out io.Writer
}

const maxAnswer = 1024

// Interactive reports whether in is a terminal.
func (p termPrompter) Interactive() bool { return isTerminal(p.in) }

// Notice prints msg when in is a terminal.
func (p termPrompter) Notice(msg string) {
	if p.Interactive() {
		fmt.Fprint(p.out, msg)
	}
}

// Prompt prints the question and reads one line; a secret line is read without echo.
func (p termPrompter) Prompt(q sshx.Question) ([]byte, error) {
	if !p.Interactive() {
		return nil, errNotInteractive
	}
	fmt.Fprint(p.out, q.Message)
	if q.Secret {
		b, err := term.ReadPassword(int(p.in.Fd())) //nolint:gosec // a file descriptor fits in an int
		fmt.Fprintln(p.out)
		if err != nil {
			return nil, fmt.Errorf("read answer: %w", err)
		}
		return b, nil
	}
	// One byte at a time, so nothing after the newline is consumed: stdin feeds the session next.
	var line []byte
	buf := make([]byte, 1)
	for len(line) < maxAnswer {
		n, err := p.in.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				break
			}
			line = append(line, buf[0])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read answer: %w", err)
		}
	}
	return bytes.TrimSuffix(line, []byte("\r")), nil
}

// isTerminal reports whether f is a terminal; nil is not.
func isTerminal(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd())) //nolint:gosec // a file descriptor fits in an int
}

// terminalSize is f's size, or zero when it has none.
func terminalSize(f *os.File) sshx.Size {
	w, h, err := term.GetSize(int(f.Fd())) //nolint:gosec // a file descriptor fits in an int
	if err != nil {
		return sshx.Size{}
	}
	return sshx.Size{Cols: w, Rows: h}
}

// rawMode puts the terminal in raw mode and returns a restore that is safe to call more than once.
func rawMode(f *os.File) (func(), error) {
	fd := int(f.Fd()) //nolint:gosec // a file descriptor fits in an int
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("raw mode: %w", err)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = term.Restore(fd, old) }) }, nil
}

// guard restores the terminal before a panic in a goroutine kills the process.
func guard(restore func()) {
	if r := recover(); r != nil {
		restore()
		panic(r)
	}
}
