//go:build windows

package sshx

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"os/exec"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
	"golang.org/x/crypto/ssh"

	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// agentListener listens on a named pipe, like Windows OpenSSH's agent (\\.\pipe\openssh-ssh-agent),
// so every agent test, the stalled one included, runs over the transport Windows uses.
func agentListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	path := `\\.\pipe\tazsh-test-agent-` + hex.EncodeToString(b)
	ln, err := winio.ListenPipe(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ln, path
}

// With SSH_AUTH_SOCK unset the app tries the OpenSSH agent's pipe; when that service is not running, the pipe
// is missing and the agent is skipped, so the key file still logs in.
func TestMissingAgentPipeSkipped(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	if _, err := login(t, ts, Auth{User: "u", Identity: id, AgentSocket: `\\.\pipe\tazsh-test-no-agent`}, "true"); err != nil {
		t.Fatal(err)
	}
}

func TestOwnKnownHostsOpenToUsersRefused(t *testing.T) {
	hk := hostKeys(t, &fakePrompter{interactive: true, answers: []string{"yes"}})
	key := sshxtest.NewSigner(t).PublicKey()
	if err := hk.Callback()("db.example.test:22", remote, key); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("icacls", hk.OwnFile, "/grant", "*S-1-5-32-545:R").CombinedOutput(); err != nil { //nolint:gosec // test's own temp path
		t.Fatalf("icacls: %v %s", err, out)
	}
	// Even a key it already holds is not accepted from a file others could have written to.
	err := hk.Callback()("db.example.test:22", remote, key)
	if err == nil || !strings.Contains(err.Error(), "can access it") || !strings.Contains(err.Error(), `icacls "`+hk.OwnFile+`"`) {
		t.Errorf("Callback = %v, want refused with the icacls hint", err)
	}
}
