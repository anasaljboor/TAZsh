// Package sshxtest runs in-process SSH servers for tests. It is imported by tests only.
package sshxtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os/exec"
	"sync"
	"testing"

	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"
)

// Server is an in-process SSH server on 127.0.0.1. It runs commands with
// the local sh and records what clients did.
type Server struct {
	Addr    string
	HostKey ssh.Signer

	mu      sync.Mutex
	tried   [][]byte // public keys offered, in order, consecutive repeats folded
	users   []string // user names that logged in
	accepts int      // TCP connections accepted
}

type Options struct {
	Keys              []ssh.PublicKey // accepted for public-key auth
	Password          string          // accepted password; "" = no password auth
	Keyboard          string          // accepted keyboard-interactive answer; "" = none
	Instruction       string          // keyboard-interactive instruction; "" = none
	Question          string          // keyboard-interactive question; "" = "Code: "
	KeyboardNoDevices bool            // offer keyboard-interactive but fail it at once, like sshd without PAM
	Forward           bool            // allow direct-tcpip, to act as a jump host
	HostKeys          []ssh.Signer    // default: one fresh ed25519 key
	Shell             glider.Handler  // handler for sessions without a command
	Requests          map[string]glider.RequestHandler
	Channels          map[string]glider.ChannelHandler // replaces the default channel handlers
}

func New(t testing.TB, o Options) *Server {
	t.Helper()
	ts := &Server{}
	if len(o.HostKeys) == 0 {
		o.HostKeys = []ssh.Signer{NewSigner(t)}
	}
	ts.HostKey = o.HostKeys[0]
	srv := &glider.Server{
		Handler: func(s glider.Session) {
			if s.RawCommand() == "" && o.Shell != nil {
				o.Shell(s)
				return
			}
			cmd := exec.Command("sh", "-c", s.RawCommand()) // #nosec G204 -- test-only server runs the test's own commands
			cmd.Stdout, cmd.Stderr = s, s.Stderr()
			// Like sshd, the session ends when the command exits, even if stdin (a terminal) never ends.
			in, err := cmd.StdinPipe()
			if err == nil {
				go func() { _, _ = io.Copy(in, s); _ = in.Close() }()
				err = cmd.Run()
			}
			var exit *exec.ExitError
			switch {
			case errors.As(err, &exit):
				_ = s.Exit(exit.ExitCode())
			case err != nil:
				_ = s.Exit(255)
			default:
				_ = s.Exit(0)
			}
		},
		PublicKeyHandler: func(ctx glider.Context, key glider.PublicKey) bool {
			ts.mu.Lock()
			if n := len(ts.tried); n == 0 || !bytes.Equal(ts.tried[n-1], key.Marshal()) {
				ts.tried = append(ts.tried, key.Marshal())
			}
			ts.mu.Unlock()
			for _, k := range o.Keys {
				if bytes.Equal(k.Marshal(), key.Marshal()) {
					ts.loggedIn(ctx.User())
					return true
				}
			}
			return false
		},
		ConnCallback: func(_ glider.Context, conn net.Conn) net.Conn {
			ts.mu.Lock()
			ts.accepts++
			ts.mu.Unlock()
			return conn
		},
	}
	srv.RequestHandlers = o.Requests
	for _, k := range o.HostKeys {
		srv.AddHostKey(k)
	}
	if o.Password != "" {
		srv.PasswordHandler = func(ctx glider.Context, pw string) bool {
			if pw == o.Password {
				ts.loggedIn(ctx.User())
				return true
			}
			return false
		}
	}
	if o.Keyboard != "" {
		srv.KeyboardInteractiveHandler = func(ctx glider.Context, ch ssh.KeyboardInteractiveChallenge) bool {
			q := o.Question
			if q == "" {
				q = "Code: "
			}
			a, err := ch("", o.Instruction, []string{q}, []bool{false})
			if err == nil && len(a) == 1 && a[0] == o.Keyboard {
				ts.loggedIn(ctx.User())
				return true
			}
			return false
		}
	}
	if o.KeyboardNoDevices {
		srv.KeyboardInteractiveHandler = func(glider.Context, ssh.KeyboardInteractiveChallenge) bool { return false }
	}
	if o.Forward {
		srv.LocalPortForwardingCallback = func(glider.Context, string, uint32) bool { return true }
		srv.ChannelHandlers = map[string]glider.ChannelHandler{
			"session":      glider.DefaultSessionHandler,
			"direct-tcpip": glider.DirectTCPIPHandler,
		}
	}
	if o.Channels != nil {
		srv.ChannelHandlers = o.Channels
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ts.Addr = ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ts
}

func (ts *Server) loggedIn(user string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.users = append(ts.users, user)
}

func (ts *Server) Snapshot() (tried [][]byte, users []string, accepts int) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([][]byte(nil), ts.tried...), append([]string(nil), ts.users...), ts.accepts
}

// NewSigner returns a fresh ed25519 key, for host keys and client keys.
func NewSigner(t testing.TB) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
