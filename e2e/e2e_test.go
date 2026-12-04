//go:build e2e

// Package e2e drives the tazsh binary against the openssh-server containers in
// docker-compose.yml. Run it with `make e2e`, which generates the key and
// starts the containers first.
package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
)

const bastionAddr = "127.0.0.1:22220"

var bin string // the tazsh binary built for this run

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "tazsh-e2e")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer func() { _ = os.RemoveAll(dir) }()
		bin = filepath.Join(dir, "tazsh")
		if out, err := exec.Command("go", "build", "-o", bin, "../cmd/tazsh").CombinedOutput(); err != nil { // #nosec G204 -- builds this repo
			fmt.Fprintf(os.Stderr, "build tazsh: %v\n%s", err, out)
			return 1
		}
		return m.Run()
	}())
}

// env is a clean environment: its own TAZSH_HOME and HOME, no agent, so the
// real ~/.ssh and the real catalog are never read.
func env(t *testing.T) []string {
	t.Helper()
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"TAZSH_HOME=" + t.TempDir(),
		"TERM=xterm-256color",
		"NO_COLOR=1",
	}
}

// tazsh runs the binary with stdin not a terminal.
func tazsh(t *testing.T, e []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(bin, args...) // #nosec G204 -- the binary this test just built
	cmd.Env = e
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return code, out.String(), errOut.String()
}

func ok(t *testing.T, e []string, args ...string) {
	t.Helper()
	if code, _, errOut := tazsh(t, e, args...); code != 0 {
		t.Fatalf("tazsh %s: exit %d: %s", strings.Join(args, " "), code, errOut)
	}
}

// catalog builds the e2e catalog with the CLI:
//
//	bastion                 127.0.0.1:22220 (published by compose)
//	Private/target          target:2222, via bastion (the name only resolves inside docker)
//	target-direct           target:2222, no jump
func catalog(t *testing.T) []string {
	t.Helper()
	waitFor(t, bastionAddr)
	key, err := filepath.Abs("testdata/id_ed25519")
	if err != nil {
		t.Fatal(err)
	}
	e := env(t)
	ok(t, e, "identity", "add", "e2e", "--key", key, "--user", "tazsh")
	ok(t, e, "host", "add", "bastion", "--address", "127.0.0.1", "--port", "22220", "--identity", "e2e")
	ok(t, e, "group", "add", "Private", "--jump", "bastion", "--identity", "e2e", "--port", "2222")
	ok(t, e, "host", "add", "target", "--address", "target", "--group", "Private")
	ok(t, e, "host", "add", "target-direct", "--address", "target", "--port", "2222", "--identity", "e2e")
	return e
}

// waitFor waits until the bastion's sshd sends a host key (max 30s): the container
// healthcheck passes, and the port accepts, before sshd answers with its current keys.
func waitFor(t *testing.T, addr string) {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		out, _ := exec.Command("ssh-keyscan", "-T", "2", "-p", port, host).Output() // #nosec G204 -- fixed test address
		if len(bytes.TrimSpace(out)) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no sshd answering on %s after 30s", addr)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// inPTY runs tazsh with a pseudo-terminal as stdin, stdout and stderr, and
// types "yes" at every host-key question. It returns the exit code and the screen.
func inPTY(t *testing.T, e []string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(bin, args...) // #nosec G204 -- the binary this test just built
	cmd.Env = e
	ptmx, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptmx.Close() }()
	var mu sync.Mutex
	var screen strings.Builder
	go func() {
		b := make([]byte, 4096)
		answered := 0
		for {
			n, err := ptmx.Read(b)
			mu.Lock()
			screen.Write(b[:n])
			asked := strings.Count(screen.String(), `Type "yes" to continue:`)
			mu.Unlock()
			for ; answered < asked; answered++ {
				_, _ = ptmx.Write([]byte("yes\n"))
			}
			if err != nil {
				return
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var werr error
	select {
	case werr = <-done:
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("tazsh did not finish")
	}
	time.Sleep(100 * time.Millisecond) // let the reader drain the last output
	mu.Lock()
	defer mu.Unlock()
	var exit *exec.ExitError
	if errors.As(werr, &exit) {
		return exit.ExitCode(), screen.String()
	}
	if werr != nil {
		t.Fatal(werr)
	}
	return 0, screen.String()
}

func TestConnect(t *testing.T) {
	e := catalog(t)

	t.Run("first connect asks for both host keys, through the bastion", func(t *testing.T) {
		code, screen := inPTY(t, e, "connect", "target", "--", "echo ok")
		if code != 0 || !strings.Contains(screen, "ok") {
			t.Fatalf("exit %d, screen:\n%s", code, screen)
		}
		if n := strings.Count(screen, "Trust this host key?"); n != 2 {
			t.Errorf("asked %d times, want 2 (bastion, then target):\n%s", n, screen)
		}
	})

	t.Run("second connect is silent", func(t *testing.T) {
		code, out, errOut := tazsh(t, e, "connect", "target", "--", "echo ok")
		if code != 0 || out != "ok\n" || strings.Contains(errOut, "Trust") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if !strings.Contains(errOut, "connecting to Private / target via bastion") {
			t.Errorf("stderr %q", errOut)
		}
	})

	t.Run("remote exit code propagates", func(t *testing.T) {
		if code, _, errOut := tazsh(t, e, "connect", "target", "--", "sh", "-c", "exit 3"); code != 3 {
			t.Errorf("exit %d, want 3: %s", code, errOut)
		}
	})

	t.Run("target is unreachable without the bastion", func(t *testing.T) {
		code, _, errOut := tazsh(t, e, "connect", "target-direct", "--", "echo ok")
		if code != 1 || !strings.Contains(errOut, "connect:") {
			t.Errorf("exit %d: %s", code, errOut)
		}
	})
}

// An identity whose key the server does not have: a clean error naming the hop, exit 1.
func TestAuthRejected(t *testing.T) {
	e := catalog(t)
	if code, screen := inPTY(t, e, "connect", "bastion", "--", "true"); code != 0 { // trust the host key first
		t.Fatalf("exit %d:\n%s", code, screen)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "id_unauthorized")
	if err := os.WriteFile(other, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	ok(t, e, "identity", "edit", "e2e", "--key", other)
	code, _, errOut := tazsh(t, e, "connect", "bastion", "--", "true")
	want := "tazsh: connect bastion: target (bastion, " + bastionAddr + "): authentication failed for tazsh (tried: key " + other + " (identity e2e))\n"
	if code != 1 || !strings.HasSuffix(errOut, want) {
		t.Errorf("exit %d, stderr %q\nwant suffix %q", code, errOut, want)
	}
}

// Recreated containers have new host keys: refused without a prompt, both fingerprints shown,
// and the user's known_hosts is only read. Runs last: it replaces the containers.
func TestHostKeyMismatch(t *testing.T) {
	e := catalog(t)
	var home, tazshHome string
	for _, kv := range e {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
		if v, ok := strings.CutPrefix(kv, "TAZSH_HOME="); ok {
			tazshHome = v
		}
	}
	userKnown := filepath.Join(home, ".ssh", "known_hosts")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	fixture := []byte("example.invalid " + string(ssh.MarshalAuthorizedKey(sshPub)))
	if err := os.MkdirAll(filepath.Dir(userKnown), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userKnown, fixture, 0o600); err != nil {
		t.Fatal(err)
	}

	if code, screen := inPTY(t, e, "connect", "bastion", "--", "true"); code != 0 {
		t.Fatalf("first connect: exit %d:\n%s", code, screen)
	}
	own := filepath.Join(tazshHome, "known_hosts")
	b, err := os.ReadFile(own) // #nosec G304 -- the test's own TAZSH_HOME
	if err != nil {
		t.Fatal(err)
	}
	_, _, oldKey, _, _, err := ssh.ParseKnownHosts(b)
	if err != nil {
		t.Fatal(err)
	}

	compose := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("docker", append([]string{"compose", "-f", "docker-compose.yml"}, args...)...).CombinedOutput(); err != nil { // #nosec G204 -- fixed test arguments
			t.Fatalf("docker compose %v: %v\n%s", args, err, out)
		}
	}
	compose("down", "-v")
	compose("up", "-d", "--wait")
	waitFor(t, bastionAddr)
	host, port, _ := net.SplitHostPort(bastionAddr)
	scan, err := exec.Command("ssh-keyscan", "-T", "2", "-t", oldKey.Type(), "-p", port, host).Output() // #nosec G204 -- fixed test address
	if err != nil {
		t.Fatal(err)
	}
	_, _, newKey, _, _, err := ssh.ParseKnownHosts(scan)
	if err != nil {
		t.Fatal(err)
	}

	code, screen := inPTY(t, e, "connect", "bastion", "--", "true")
	for _, want := range []string{"HOST KEY MISMATCH", ssh.FingerprintSHA256(oldKey), ssh.FingerprintSHA256(newKey), "known_hosts:1"} {
		if !strings.Contains(screen, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if code == 0 || strings.Contains(screen, "Trust this host key") {
		t.Errorf("exit %d, screen:\n%s", code, screen)
	}
	if after, err := os.ReadFile(userKnown); err != nil || !bytes.Equal(after, fixture) { // #nosec G304 -- the test's own HOME
		t.Errorf("user known_hosts changed: %v\n%s", err, after)
	}
}
