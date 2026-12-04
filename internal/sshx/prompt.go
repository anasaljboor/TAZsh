// Package sshx connects to hosts over SSH: host keys, authentication, jump
// chains and sessions. It reads key files and talks to the network, so the
// security rules in CLAUDE.md apply in full.
package sshx

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/term"
)

// ErrNotInteractive means there is no terminal to ask the user on.
var ErrNotInteractive = errors.New("not interactive: no terminal to ask on")

// Prompter asks the user a question. Secret answers are not echoed; callers
// zero the returned bytes when done. Tests answer through their own Prompter.
type Prompter interface {
	Interactive() bool
	Prompt(msg string, secret bool) ([]byte, error)
	Notice(msg string) // shows msg without asking anything
}

// TermPrompter asks on a terminal: the question goes to Out, the answer comes from In.
type TermPrompter struct {
	In  *os.File
	Out io.Writer
}

const maxAnswer = 1024

// Interactive reports whether In is a terminal.
func (p TermPrompter) Interactive() bool {
	return p.In != nil && term.IsTerminal(int(p.In.Fd())) //nolint:gosec // a file descriptor fits in an int
}

// Notice prints msg when In is a terminal.
func (p TermPrompter) Notice(msg string) {
	if p.Interactive() {
		fmt.Fprint(p.Out, msg)
	}
}

// Prompt prints msg and reads one line; a secret line is read without echo.
func (p TermPrompter) Prompt(msg string, secret bool) ([]byte, error) {
	if !p.Interactive() {
		return nil, ErrNotInteractive
	}
	fmt.Fprint(p.Out, msg)
	if secret {
		b, err := term.ReadPassword(int(p.In.Fd())) //nolint:gosec // a file descriptor fits in an int
		fmt.Fprintln(p.Out)
		if err != nil {
			return nil, fmt.Errorf("read answer: %w", err)
		}
		return b, nil
	}
	// One byte at a time, so nothing after the newline is consumed: stdin feeds the session next.
	var line []byte
	buf := make([]byte, 1)
	for len(line) < maxAnswer {
		n, err := p.In.Read(buf)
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
