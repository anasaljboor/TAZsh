package sshx

import (
	"fmt"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// login authenticates to ts with a and the server's own host key, then runs cmd.
func login(t *testing.T, ts *sshxtest.Server, a Auth, cmd string) (string, error) {
	t.Helper()
	cb, done := a.Methods()
	defer done()
	c, err := ssh.Dial("tcp", ts.Addr, &ssh.ClientConfig{
		User: a.User, AuthCallback: cb, HostKeyCallback: ssh.FixedHostKey(ts.HostKey.PublicKey()),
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
