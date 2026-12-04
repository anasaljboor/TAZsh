package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"

	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// dialTo serves one host with shell as its login shell and connects to it.
func dialTo(t *testing.T, shell glider.Handler) *Client {
	t.Helper()
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}, Shell: shell})
	c, err := Dial(context.Background(), hop(t, ts.Addr, "h", "u", id),
		Options{HostKeys: hostKeys(t, nil, knownLine(ts, ts.HostKey.PublicKey()))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestRunCommand(t *testing.T) {
	c := dialTo(t, nil)
	var out, errOut bytes.Buffer
	code, err := c.Run(context.Background(), "cat; echo err >&2; exit 7", false,
		IO{Stdin: strings.NewReader("in\n"), Stdout: &out, Stderr: &errOut})
	if code != 7 || err != nil || out.String() != "in\n" || errOut.String() != "err\n" {
		t.Errorf("code %d, err %v, stdout %q, stderr %q", code, err, out.String(), errOut.String())
	}
}

func TestRunShellGetsTerminal(t *testing.T) {
	c := dialTo(t, func(s glider.Session) {
		p, _, ok := s.Pty()
		_, _ = fmt.Fprintf(s, "%v %s %dx%d", ok, p.Term, p.Window.Width, p.Window.Height)
		_ = s.Exit(0)
	})
	var out bytes.Buffer
	for _, tt := range []struct{ termType, want string }{
		{"", "true xterm-256color 80x24"},
		{"vt100", "true vt100 80x24"},
	} {
		out.Reset()
		if code, err := c.Run(context.Background(), "", false, IO{Stdout: &out, TermType: tt.termType}); code != 0 || err != nil {
			t.Fatalf("code %d, err %v", code, err)
		}
		if out.String() != tt.want {
			t.Errorf("TERM %q: remote saw %q, want %q", tt.termType, out.String(), tt.want)
		}
	}
}

func TestRunCommandWithTerminal(t *testing.T) {
	c := dialTo(t, nil)
	var out bytes.Buffer
	if code, err := c.Run(context.Background(), "echo ok", true, IO{Stdout: &out}); code != 0 || err != nil || out.String() != "ok\r\n" { // a remote terminal turns \n into \r\n
		t.Errorf("code %d, err %v, out %q", code, err, out.String())
	}
}

func TestRunContextCancel(t *testing.T) {
	c := dialTo(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	code, err := c.Run(ctx, "sleep 10", false, IO{})
	if code != 1 || !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
		t.Errorf("code %d, err %v, after %s", code, err, time.Since(start))
	}
}

func TestRunConnectionDrops(t *testing.T) {
	c := dialTo(t, func(s glider.Session) {
		_ = s.Context().Value(glider.ContextKeyConn).(*ssh.ServerConn).Close()
	})
	if code, err := c.Run(context.Background(), "", false, IO{}); code == 0 || err == nil {
		t.Errorf("code %d, err %v", code, err)
	}
}
