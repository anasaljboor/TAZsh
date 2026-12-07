//go:build unix

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	glider "github.com/gliderlabs/ssh"
)

func TestSIGTERMRestoresTerminal(t *testing.T) {
	sshHost(t, func(s glider.Session) {
		_, _ = io.WriteString(s, "remote shell\r\n")
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		<-s.Context().Done()
	})
	code, screen, before, after := inPTY(t, nil, "connect", "db-1")
	if code != 143 || !strings.Contains(screen, "tazsh: interrupted (SIGTERM)") {
		t.Errorf("exit %d, screen %q", code, screen)
	}
	if before != after {
		t.Errorf("terminal state changed:\nbefore %s\nafter  %s", before, after)
	}
}

// A shell starts at the local terminal's size, and a local resize (SIGWINCH) reaches the remote.
func TestResizeReachesRemote(t *testing.T) {
	sshHost(t, func(s glider.Session) {
		p, winCh, _ := s.Pty()
		_, _ = fmt.Fprintf(s, "start %dx%d;", p.Window.Width, p.Window.Height)
		for w := range winCh {
			if w.Width == 120 {
				_, _ = fmt.Fprintf(s, "resized %dx%d\r\n", w.Width, w.Height)
				_ = s.Exit(0)
				return
			}
		}
	})
	needPTY(t)
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptmx.Close(); _ = tty.Close() }()
	if err := pty.Setsize(tty, &pty.Winsize{Rows: 30, Cols: 100}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var screen bytes.Buffer
	go func() {
		b := make([]byte, 1024)
		for {
			n, err := ptmx.Read(b)
			mu.Lock()
			screen.Write(b[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	shown := func() string { mu.Lock(); defer mu.Unlock(); return screen.String() }
	before := stty(t, tty)
	done := make(chan int, 1)
	go func() { done <- run([]string{"connect", "db-1"}, tty, tty, tty) }()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case code := <-done:
			if code != 0 || !strings.Contains(shown(), "start 100x30;resized 120x40") {
				t.Fatalf("exit %d, screen %q", code, shown())
			}
			if after := stty(t, tty); after != before {
				t.Errorf("terminal not restored:\nbefore %s\nafter  %s", before, after)
			}
			return
		case <-time.After(20 * time.Millisecond):
			if strings.Contains(shown(), "start") { // SIGWINCH is ignored by default: safe to send to the test process
				_ = pty.Setsize(tty, &pty.Winsize{Rows: 40, Cols: 120})
				_ = syscall.Kill(os.Getpid(), syscall.SIGWINCH)
			}
		case <-deadline:
			t.Fatalf("no resize reached the remote; screen %q", shown())
		}
	}
}
