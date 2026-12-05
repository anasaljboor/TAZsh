package sshx

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	glider "github.com/gliderlabs/ssh"
)

func TestRunResize(t *testing.T) {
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
	resize := make(chan Size, 1)
	var out syncBuffer
	done := make(chan error, 1)
	go func() {
		_, err := c.Run(context.Background(), "", true, IO{Stdout: &out, Size: Size{100, 30}, Resize: resize})
		done <- err
	}()
	deadline := time.After(5 * time.Second)
	for sent := false; ; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if out.String() != "start 100x30;resized 120x40" {
				t.Errorf("remote saw %q", out.String())
			}
			return
		case <-time.After(20 * time.Millisecond):
			if !sent && len(out.String()) > 0 { // resize only once the starting size was seen
				resize <- Size{120, 40}
				sent = true
			}
		case <-deadline:
			t.Fatal("no resize reached the server")
		}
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

func TestRunTerminalType(t *testing.T) {
	c := dialTo(t, func(s glider.Session) {
		p, _, ok := s.Pty()
		_, _ = fmt.Fprintf(s, "%v %s %dx%d", ok, p.Term, p.Window.Width, p.Window.Height)
		_ = s.Exit(0)
	})
	for _, tt := range []struct {
		termType string
		size     Size
		want     string
	}{
		{"", Size{}, "true xterm-256color 80x24"},
		{"vt100", Size{132, 50}, "true vt100 132x50"},
	} {
		var out bytes.Buffer
		if code, err := c.Run(context.Background(), "", true, IO{Stdout: &out, TermType: tt.termType, Size: tt.size}); code != 0 || err != nil {
			t.Fatalf("code %d, err %v", code, err)
		}
		if out.String() != tt.want {
			t.Errorf("TERM %q: remote saw %q, want %q", tt.termType, out.String(), tt.want)
		}
	}
}
