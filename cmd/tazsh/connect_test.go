package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// sshHost serves one host in-process and adds it to a fresh catalog as Prod/db-1
// (env prod, user deploy, identity k) with its host key already trusted.
// HOME is a temp dir, so the real ~/.ssh is never read, and there is no agent.
func sshHost(t *testing.T, shell glider.Handler) (*sshxtest.Server, string) {
	t.Helper()
	h := home(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("NO_COLOR", "")

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_test")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{signer.PublicKey()}, Shell: shell})
	host, port, _ := net.SplitHostPort(srv.Addr)
	ok(t, "identity", "add", "k", "--key", keyPath)
	ok(t, "group", "add", "Prod", "--env", "prod", "--identity", "k", "--user", "deploy")
	ok(t, "host", "add", "db-1", "--address", host, "--port", port, "--group", "Prod")
	known := filepath.Join(h, "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(srv.Addr)}, srv.HostKey.PublicKey()) + "\n"
	if err := os.WriteFile(known, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, known
}

func TestConnectRunsCommand(t *testing.T) {
	sshHost(t, nil)
	code, out, errOut := tazsh(t, "", "connect", "db-1", "--", "sh", "-c", "echo out; echo err >&2; exit 3")
	if code != 3 || out != "out\n" || !strings.Contains(errOut, "err\n") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.HasPrefix(errOut, "connecting to Prod / db-1 (PROD)\n") {
		t.Errorf("stderr does not start with the connecting line: %q", errOut)
	}
	// One argument is sent as written, so the remote shell sees the pipe.
	if code, out, _ := tazsh(t, "", "connect", "db-1", "--", "echo a | tr a b"); code != 0 || out != "b\n" {
		t.Errorf("one-argument command: exit %d, %q", code, out)
	}
	if code, out, _ := tazsh(t, "piped in\n", "connect", "db-1", "--", "cat"); code != 0 || out != "piped in\n" {
		t.Errorf("stdin: exit %d, %q", code, out)
	}
}

func TestConnectDryRun(t *testing.T) {
	srv, _ := sshHost(t, nil)
	out := ok(t, "connect", "db-1", "--dry-run")
	if !strings.HasPrefix(out, "you → Prod / db-1 (deploy@"+srv.Addr+")\n") || !strings.Contains(out, "key ") {
		t.Errorf("dry run:\n%s", out)
	}
	if _, _, accepts := srv.Snapshot(); accepts != 0 {
		t.Errorf("dry run opened %d connections", accepts)
	}
}

func TestConnectDryRunJumpChain(t *testing.T) {
	sshHost(t, nil)
	ok(t, "host", "add", "bastion", "--address", "10.0.0.1", "--user", "jump")
	ok(t, "group", "edit", "Prod", "--jump", "bastion")
	out := ok(t, "connect", "Prod/db-1", "--dry-run")
	if !strings.HasPrefix(out, "you → bastion (jump@10.0.0.1:22) → Prod / db-1 (deploy@") {
		t.Errorf("dry run:\n%s", out)
	}
	if !strings.Contains(out, "  bastion: nothing") {
		t.Errorf("bastion has no auth to try:\n%s", out)
	}
}

func TestConnectErrors(t *testing.T) {
	_, known := sshHost(t, nil)
	if errOut := fails(t, 1, "connect", "nope"); !strings.Contains(errOut, "not found") {
		t.Errorf("unknown host ref: %s", errOut)
	}
	for _, args := range [][]string{{"connect"}, {"connect", "a", "b"}, {"connect", "db-1", "-t"}, {"connect", "db-1", "--bogus"}} {
		fails(t, 2, args...)
	}
	// Unknown host key, stdin not a terminal: refused, nothing recorded.
	if err := os.Remove(known); err != nil {
		t.Fatal(err)
	}
	if errOut := fails(t, 1, "connect", "db-1", "--", "true"); !strings.Contains(errOut, "connect once from a terminal") {
		t.Errorf("unknown host key: %s", errOut)
	}
	if _, err := os.Stat(known); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("known_hosts written: %v", err)
	}
}

func TestConnectLineColour(t *testing.T) {
	sshHost(t, nil)
	code, _, errOut := tazsh(t, "", "connect", "db-1", "--", "true")
	if code != 0 || strings.Contains(errOut, "\x1b[") {
		t.Errorf("colour on a non-terminal: exit %d, %q", code, errOut)
	}
}

func TestRemoteCommandQuoting(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"ls -l | wc"}, "ls -l | wc"},
		{[]string{"sh", "-c", "exit 3"}, "sh -c 'exit 3'"},
		{[]string{"echo", "it's"}, `echo 'it'\''s'`},
		{nil, ""},
	} {
		if got := remoteCommand(tt.args); got != tt.want {
			t.Errorf("remoteCommand(%q) = %q, want %q", tt.args, got, tt.want)
		}
	}
}

// inPTY runs connect with a pseudo-terminal as stdin, stdout and stderr, and
// returns the exit code, everything written to the terminal, and its termios
// state (stty -g) before and after.
func inPTY(t *testing.T, answer func(screen string) string, args ...string) (code int, screen, before, after string) {
	t.Helper()
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ptmx.Close(); _ = tty.Close() }()

	var mu sync.Mutex
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() { // the terminal's screen: read everything, answer prompts
		defer close(done)
		b := make([]byte, 1024)
		for {
			n, err := ptmx.Read(b)
			mu.Lock()
			buf.Write(b[:n])
			s := buf.String()
			mu.Unlock()
			if answer != nil {
				if a := answer(s); a != "" {
					_, _ = ptmx.Write([]byte(a))
					answer = nil
				}
			}
			if err != nil {
				return
			}
		}
	}()

	before = stty(t, tty)
	code = run(args, tty, tty, tty)
	after = stty(t, tty)
	_ = tty.Close()
	_ = ptmx.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	mu.Lock()
	defer mu.Unlock()
	return code, buf.String(), before, after
}

func stty(t *testing.T, tty *os.File) string {
	t.Helper()
	cmd := exec.Command("stty", "-g")
	cmd.Stdin = tty
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestInteractiveShellRestoresTerminal(t *testing.T) {
	for name, shell := range map[string]glider.Handler{
		"normal exit": func(s glider.Session) {
			_, _ = io.WriteString(s, "remote shell\r\n")
			_ = s.Exit(0)
		},
		"server closes": func(s glider.Session) {
			_, _ = io.WriteString(s, "going away\r\n")
			_ = s.Context().Value(glider.ContextKeyConn).(*ssh.ServerConn).Close()
		},
	} {
		t.Run(name, func(t *testing.T) {
			sshHost(t, shell)
			_, screen, before, after := inPTY(t, nil, "connect", "db-1")
			if before != after {
				t.Errorf("terminal state changed:\nbefore %s\nafter  %s", before, after)
			}
			if !strings.Contains(screen, "remote shell") && !strings.Contains(screen, "going away") {
				t.Errorf("screen: %q", screen)
			}
		})
	}
}

func TestTrustHostKeyOnTerminal(t *testing.T) {
	_, known := sshHost(t, nil)
	if err := os.Remove(known); err != nil {
		t.Fatal(err)
	}
	yes := func(screen string) string {
		if strings.Contains(screen, `Type "yes" to continue:`) {
			return "yes\n"
		}
		return ""
	}
	code, screen, before, after := inPTY(t, yes, "connect", "db-1", "--", "echo trusted")
	if code != 0 || !strings.Contains(screen, "trusted") || before != after {
		t.Fatalf("exit %d, screen %q", code, screen)
	}
	if fi, err := os.Stat(known); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("known_hosts: %v %v", fi, err)
	}
	// Second connect: no question.
	code, screen, _, _ = inPTY(t, nil, "connect", "db-1", "--", "echo again")
	if code != 0 || strings.Contains(screen, "Trust this host key") {
		t.Errorf("second connect: exit %d, screen %q", code, screen)
	}
}

// Exit codes and messages, like ssh where scripts care (spec 005b).
func TestConnectExitCodes(t *testing.T) {
	closeConn := func(s glider.Session) {
		_ = s.Context().Value(glider.ContextKeyConn).(*ssh.ServerConn).Close()
	}
	killed := func(s glider.Session) { // the test server cannot kill a command: say so like sshd would
		_, _ = s.SendRequest("exit-signal", false, ssh.Marshal(struct {
			Signal      string
			CoreDumped  bool
			Error, Lang string
		}{Signal: "KILL"}))
		_ = s.Close()
	}
	for _, tt := range []struct {
		name  string
		shell glider.Handler
		args  []string
		code  int
		msg   string
	}{
		{"remote exit status", nil, []string{"--", "exit 7"}, 7, ""},
		{"remote killed by a signal", killed, nil, 255, "tazsh: remote command killed by signal KILL\n"},
		{"session lost", closeConn, nil, 255, "tazsh: connection to Prod / db-1 lost\n"},
		// The remote shell's parent is this test process: it signals tazsh.
		{"SIGTERM", nil, []string{"--", "kill -TERM $PPID; sleep 5"}, 143, "tazsh: interrupted (SIGTERM)\n"},
		{"SIGHUP", nil, []string{"--", "kill -HUP $PPID; sleep 5"}, 129, "tazsh: interrupted (SIGHUP)\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sshHost(t, tt.shell)
			code, _, errOut := tazsh(t, "", append([]string{"connect", "db-1"}, tt.args...)...)
			_, msg, _ := strings.Cut(errOut, "\n") // after the connecting line
			if code != tt.code || msg != tt.msg {
				t.Errorf("exit %d, stderr after connecting line %q; want %d, %q", code, msg, tt.code, tt.msg)
			}
		})
	}
}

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

func TestConnectAuthFailed(t *testing.T) {
	sshHost(t, nil)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "id_other")
	if err := os.WriteFile(other, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	ok(t, "identity", "edit", "k", "--key", other)
	errOut := fails(t, 1, "connect", "db-1", "--", "true")
	want := "tazsh: connect Prod / db-1: target (Prod / db-1, "
	if !strings.Contains(errOut, want) || !strings.Contains(errOut, "): authentication failed for deploy (tried: key "+other+" (identity k))\n") {
		t.Errorf("stderr: %q", errOut)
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
