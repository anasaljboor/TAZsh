package sshx

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"sync"
	"testing"

	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"
)

// testServer is an in-process SSH server on 127.0.0.1. It runs commands with
// the local sh and records what clients did.
type testServer struct {
	addr    string
	hostKey ssh.Signer

	mu      sync.Mutex
	tried   [][]byte // public keys offered, in order, consecutive repeats folded
	users   []string // user names that logged in
	accepts int      // TCP connections accepted
}

type serverOpts struct {
	keys     []ssh.PublicKey // accepted for public-key auth
	password string          // accepted password; "" = no password auth
	keyboard string          // accepted keyboard-interactive answer; "" = none
	forward  bool            // allow direct-tcpip, to act as a jump host
	hostKeys []ssh.Signer    // default: one fresh ed25519 key
	shell    glider.Handler  // handler for sessions without a command
	requests map[string]glider.RequestHandler
}

func newServer(t *testing.T, o serverOpts) *testServer {
	t.Helper()
	ts := &testServer{}
	if len(o.hostKeys) == 0 {
		o.hostKeys = []ssh.Signer{ed25519Key(t)}
	}
	ts.hostKey = o.hostKeys[0]
	srv := &glider.Server{
		Handler: func(s glider.Session) {
			if s.RawCommand() == "" && o.shell != nil {
				o.shell(s)
				return
			}
			cmd := exec.Command("sh", "-c", s.RawCommand()) //nolint:gosec // test server runs the test's own commands
			cmd.Stdin, cmd.Stdout, cmd.Stderr = s, s, s.Stderr()
			err := cmd.Run()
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
			for _, k := range o.keys {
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
	srv.RequestHandlers = o.requests
	for _, k := range o.hostKeys {
		srv.AddHostKey(k)
	}
	if o.password != "" {
		srv.PasswordHandler = func(ctx glider.Context, pw string) bool {
			if pw == o.password {
				ts.loggedIn(ctx.User())
				return true
			}
			return false
		}
	}
	if o.keyboard != "" {
		srv.KeyboardInteractiveHandler = func(ctx glider.Context, ch ssh.KeyboardInteractiveChallenge) bool {
			a, err := ch("", "", []string{"Code: "}, []bool{false})
			if err == nil && len(a) == 1 && a[0] == o.keyboard {
				ts.loggedIn(ctx.User())
				return true
			}
			return false
		}
	}
	if o.forward {
		srv.LocalPortForwardingCallback = func(glider.Context, string, uint32) bool { return true }
		srv.ChannelHandlers = map[string]glider.ChannelHandler{
			"session":      glider.DefaultSessionHandler,
			"direct-tcpip": glider.DirectTCPIPHandler,
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ts.addr = ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ts
}

func (ts *testServer) loggedIn(user string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.users = append(ts.users, user)
}

func (ts *testServer) snapshot() (tried [][]byte, users []string, accepts int) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([][]byte(nil), ts.tried...), append([]string(nil), ts.users...), ts.accepts
}

// login authenticates to ts with a and the server's own host key, then runs cmd.
func login(t *testing.T, ts *testServer, a Auth, cmd string) (string, error) {
	t.Helper()
	cb, done := a.Methods()
	defer done()
	c, err := ssh.Dial("tcp", ts.addr, &ssh.ClientConfig{
		User: a.User, AuthCallback: cb, HostKeyCallback: ssh.FixedHostKey(ts.hostKey.PublicKey()),
	})
	if err != nil {
		return "", fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = c.Close() }()
	s, err := c.NewSession()
	if err != nil {
		return "", fmt.Errorf("session: %w", err)
	}
	defer func() { _ = s.Close() }()
	out, err := s.Output(cmd)
	return string(out), err
}
