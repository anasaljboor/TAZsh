//go:build e2e

// Package e2e drives the tazsh binary against the openssh-server containers in
// docker-compose.yml. Run it with `make e2e`, which generates the key and
// starts the containers first.
package e2e

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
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

// waitFor waits until the bastion's sshd sends its banner.
func waitFor(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			b := make([]byte, 4)
			_, err = io.ReadFull(c, b)
			_ = c.Close()
			if err == nil && string(b) == "SSH-" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no sshd on %s: %v", addr, err)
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
