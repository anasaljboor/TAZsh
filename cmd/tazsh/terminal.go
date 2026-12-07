package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync"

	"golang.org/x/term"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// errNotInteractive means there is no terminal to ask on.
var errNotInteractive = errors.New("not interactive: no terminal to ask on")

// termPrompter asks on a terminal: the question goes to out, the answer comes from in.
// It is the app's Prompter for the CLI.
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
// For a host key, "yes" confirms the fingerprint the question showed; anything else trusts nothing.
func (p termPrompter) Prompt(q *pb.PromptAsk) (*pb.PromptAnswer, error) {
	b, err := p.readAnswer(q)
	if err != nil {
		return nil, err
	}
	if q.GetKind() != pb.PromptKind_PROMPT_KIND_HOST_KEY {
		return &pb.PromptAnswer{Answer: b}, nil
	}
	if string(b) != "yes" {
		return &pb.PromptAnswer{}, nil
	}
	return &pb.PromptAnswer{ConfirmFingerprint: q.GetHostKey().GetFingerprint()}, nil
}

func (p termPrompter) readAnswer(q *pb.PromptAsk) ([]byte, error) {
	if !p.Interactive() {
		return nil, errNotInteractive
	}
	fmt.Fprint(p.out, q.GetMessage())
	if q.GetSecret() {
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

// terminalSize is f's size, or nil when it has none.
func terminalSize(f *os.File) *pb.TerminalSize {
	w, h, err := term.GetSize(int(f.Fd())) //nolint:gosec // a file descriptor fits in an int
	if err != nil {                        // Windows reads the size only from an output handle, not from stdin
		w, h, err = term.GetSize(int(os.Stdout.Fd())) //nolint:gosec // a file descriptor fits in an int
	}
	if err != nil || w < 0 || h < 0 || w > math.MaxInt32 || h > math.MaxInt32 {
		return nil
	}
	return &pb.TerminalSize{Cols: int32(w), Rows: int32(h)}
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
