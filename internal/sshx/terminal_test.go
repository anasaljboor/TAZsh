//go:build unix

package sshx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	glider "github.com/gliderlabs/ssh"
)

// openPTY returns a pseudo-terminal: the terminal side (what the program reads
// and writes) and the screen side (what the test types into and reads from).
func openPTY(t *testing.T, rows, cols uint16) (tty, screen *os.File) {
	t.Helper()
	screen, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = screen.Close(); _ = tty.Close() })
	if err := pty.Setsize(tty, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, screen) }() // keep the screen drained so writes never block
	return tty, screen
}

func sttyState(t *testing.T, tty *os.File) string {
	t.Helper()
	cmd := exec.Command("stty", "-g")
	cmd.Stdin = tty
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRunOnTerminal(t *testing.T) {
	c := dialTo(t, func(s glider.Session) {
		p, winCh, _ := s.Pty()
		_, _ = fmt.Fprintf(s, "start %dx%d;", p.Window.Width, p.Window.Height)
		for w := range winCh {
			if w.Width == 120 {
				_, _ = fmt.Fprintf(s, "resized %dx%d", w.Width, w.Height)
				_ = s.Exit(0)
				return
			}
		}
	})
	tty, _ := openPTY(t, 30, 100)
	before := sttyState(t, tty)

	var out syncBuffer
	done := make(chan error, 1)
	go func() {
		_, err := c.Run(context.Background(), "", false, IO{Stdin: strings.NewReader(""), Stdout: &out, Term: tty})
		done <- err
	}()
	// SIGWINCH is ignored by default, so sending it to the test process is safe.
	// Repeat until Run has its handler installed.
	deadline := time.After(5 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for waiting := true; waiting; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			waiting = false
		case <-tick.C:
			if !strings.HasPrefix(out.String(), "start") {
				continue // resize only once the starting size was sent
			}
			if err := pty.Setsize(tty, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
				t.Fatal(err)
			}
			_ = syscall.Kill(os.Getpid(), syscall.SIGWINCH)
		case <-deadline:
			t.Fatal("no resize reached the server")
		}
	}
	if out.String() != "start 100x30;resized 120x40" {
		t.Errorf("remote saw %q", out.String())
	}
	if after := sttyState(t, tty); after != before {
		t.Errorf("terminal not restored:\nbefore %safter  %s", before, after)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p) //nolint:wrapcheck // bytes.Buffer never fails
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunShellGetsTerminal(t *testing.T) {
	c := dialTo(t, func(s glider.Session) {
		p, _, ok := s.Pty()
		_, _ = fmt.Fprintf(s, "%v %s %dx%d", ok, p.Term, p.Window.Width, p.Window.Height)
		_ = s.Exit(0)
	})
	tty, _ := openPTY(t, 24, 80)
	for _, tt := range []struct{ termType, want string }{
		{"", "true xterm-256color 80x24"},
		{"vt100", "true vt100 80x24"},
	} {
		var out bytes.Buffer
		if code, err := c.Run(context.Background(), "", false, IO{Stdout: &out, Term: tty, TermType: tt.termType}); code != 0 || err != nil {
			t.Fatalf("code %d, err %v", code, err)
		}
		if out.String() != tt.want {
			t.Errorf("TERM %q: remote saw %q, want %q", tt.termType, out.String(), tt.want)
		}
	}
}

func TestTermPrompterOnTerminal(t *testing.T) {
	screen, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = screen.Close(); _ = tty.Close() }()
	var shown bytes.Buffer
	p := TermPrompter{In: tty, Out: &shown}
	if !p.Interactive() {
		t.Fatal("a pty is not interactive")
	}
	for _, tt := range []struct {
		secret bool
		typed  string
		want   string
	}{
		{false, "yes\nnext", "yes"}, // "next" stays unread for the session
		{true, "hunter2\n", "hunter2"},
	} {
		if _, err := screen.Write([]byte(tt.typed)); err != nil {
			t.Fatal(err)
		}
		got, err := p.Prompt("Q? ", tt.secret)
		if err != nil || string(got) != tt.want {
			t.Errorf("secret=%v: got %q, err %v", tt.secret, got, err)
		}
		if tt.secret == false {
			// Drop "next" and the echo before the secret round.
			_, _ = screen.Write([]byte("\n"))
			_, _ = p.Prompt("", false)
		}
	}
	if !strings.HasPrefix(shown.String(), "Q? ") {
		t.Errorf("prompt shown: %q", shown.String())
	}
}
