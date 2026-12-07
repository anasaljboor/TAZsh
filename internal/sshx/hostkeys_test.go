package sshx

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"github.com/anasaljboor/tazsh/internal/private"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// fakePrompter answers from a list and records every question.
type fakePrompter struct {
	interactive bool
	answers     []string
	asked       []string
	kinds       []PromptKind
	told        []string // Notice messages
}

func (p *fakePrompter) Notice(msg string) { p.told = append(p.told, msg) }

func (p *fakePrompter) Interactive() bool { return p.interactive }

func (p *fakePrompter) Prompt(q Question) ([]byte, error) {
	p.asked = append(p.asked, q.Message)
	p.kinds = append(p.kinds, q.Kind)
	if !p.interactive {
		return nil, ErrNotInteractive
	}
	if len(p.answers) == 0 {
		return nil, errors.New("fakePrompter: no answer left")
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	return []byte(a), nil
}

// ConfirmHostKey takes the next answer: "yes" confirms.
func (p *fakePrompter) ConfirmHostKey(q Question) (bool, error) {
	a, err := p.Prompt(q)
	return string(a) == "yes", err
}

func rsaKey(t *testing.T) ssh.Signer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// hostKeys returns a HostKeys over a temp TAZsh file and a "user" known_hosts
// fixture whose bytes must not change during the test.
func hostKeys(t *testing.T, p Prompter, userLines ...string) *HostKeys {
	t.Helper()
	dir := t.TempDir()
	user := filepath.Join(dir, "user_known_hosts")
	fixture := []byte(strings.Join(append([]string{"# user fixture, read only"}, userLines...), "\n") + "\n")
	if err := os.WriteFile(user, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if got, err := os.ReadFile(user); err != nil || !bytes.Equal(got, fixture) { //nolint:gosec // test reads its own temp file
			t.Errorf("user known_hosts fixture changed (err %v)", err)
		}
	})
	return &HostKeys{UserFile: user, OwnFile: filepath.Join(dir, "tazsh", "known_hosts"), Prompter: p}
}

var remote = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}

func TestUnknownHostTrustedWithYes(t *testing.T) {
	p := &fakePrompter{interactive: true, answers: []string{"yes"}}
	hk := hostKeys(t, p)
	key := sshxtest.NewSigner(t).PublicKey()
	if err := hk.Callback()("db.example.test:2222", remote, key); err != nil {
		t.Fatalf("trust: %v", err)
	}
	q := p.asked[0]
	if p.kinds[0] != PromptHostKey {
		t.Errorf("kind = %v", p.kinds[0])
	}
	for _, want := range []string{"[db.example.test]:2222", "ssh-ed25519", ssh.FingerprintSHA256(key), `Type "yes"`} {
		if !strings.Contains(q, want) {
			t.Errorf("question lacks %q:\n%s", want, q)
		}
	}
	fi, err := os.Stat(hk.OwnFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" { // no mode bits: the DACL is checked (exact entries: internal/private)
		if err := private.Check(hk.OwnFile, fi); err != nil {
			t.Errorf("own known_hosts: %v", err)
		}
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("own known_hosts mode %v", fi.Mode().Perm())
	}
	if got, _ := os.ReadFile(hk.OwnFile); !strings.HasPrefix(string(got), "[db.example.test]:2222 ssh-ed25519 ") { //nolint:gosec // temp file
		t.Errorf("recorded line: %q", got)
	}
	// Second connect: silent.
	if err := hk.Callback()("db.example.test:2222", remote, key); err != nil || len(p.asked) != 1 {
		t.Errorf("second check: err %v, asked %d times", err, len(p.asked))
	}
}

func TestUnknownHostNotTrusted(t *testing.T) {
	for _, tt := range []struct {
		name string
		p    *fakePrompter
	}{
		{"answer y", &fakePrompter{interactive: true, answers: []string{"y"}}},
		{"answer no", &fakePrompter{interactive: true, answers: []string{"no"}}},
		{"answer YES", &fakePrompter{interactive: true, answers: []string{"YES"}}},
		{"non-interactive", &fakePrompter{}},
		{"no answer", &fakePrompter{interactive: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hk := hostKeys(t, tt.p)
			if err := hk.Callback()("db.example.test:22", remote, sshxtest.NewSigner(t).PublicKey()); !errors.Is(err, ErrHostKeyUnknown) {
				t.Fatalf("err = %v, want ErrHostKeyUnknown", err)
			}
			if _, err := os.Stat(hk.OwnFile); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("own known_hosts written: %v", err)
			}
			if !tt.p.interactive && len(tt.p.asked) != 0 {
				t.Error("non-interactive run was prompted")
			}
		})
	}
}

// A hostname with known_hosts pattern characters is refused before anyone is asked:
// recorded as a line, "db,*" would trust this key for every port-22 host, and
// "10.0.0.9:2222" on port 22 would trust it for 10.0.0.9 port 2222.
func TestPatternHostnameRefused(t *testing.T) {
	key := sshxtest.NewSigner(t).PublicKey()
	for _, h := range []string{"victim.test,*:22", "x,bank.test:22", "@cert-authority *:22", "*:22", "[a,b]:2222", "[10.0.0.9:2222]:22"} {
		p := &fakePrompter{interactive: true, answers: []string{"yes"}}
		hk := hostKeys(t, p)
		if err := hk.Callback()(h, remote, key); err == nil || len(p.asked) != 0 {
			t.Errorf("%s: err %v, asked %d", h, err, len(p.asked))
		}
		if _, err := os.Stat(hk.OwnFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: known_hosts written", h)
		}
	}
}

func TestNilPrompterNeverTrusts(t *testing.T) {
	hk := hostKeys(t, nil)
	if err := hk.Callback()("db.example.test:22", remote, sshxtest.NewSigner(t).PublicKey()); err == nil ||
		!strings.Contains(err.Error(), "connect once from a terminal") {
		t.Errorf("err = %v", err)
	}
}

func TestMismatchRefusedWithoutPrompt(t *testing.T) {
	known, offered := sshxtest.NewSigner(t).PublicKey(), sshxtest.NewSigner(t).PublicKey()
	line := knownhosts.Line([]string{"db.example.test"}, known)

	t.Run("user file", func(t *testing.T) {
		p := &fakePrompter{interactive: true, answers: []string{"yes"}}
		hk := hostKeys(t, p, line)
		err := hk.Callback()("db.example.test:22", remote, offered)
		checkMismatch(t, err, offered, hk.UserFile+":2")
		if len(p.asked) != 0 {
			t.Error("mismatch prompted the user")
		}
	})
	t.Run("own file", func(t *testing.T) {
		p := &fakePrompter{interactive: true, answers: []string{"yes"}}
		hk := hostKeys(t, p)
		if err := os.MkdirAll(filepath.Dir(hk.OwnFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hk.OwnFile, []byte("# mine\n"+line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		checkMismatch(t, hk.Callback()("db.example.test:22", remote, offered), offered, hk.OwnFile+":2")
		if len(p.asked) != 0 {
			t.Error("mismatch prompted the user")
		}
	})
}

func checkMismatch(t *testing.T, err error, offered ssh.PublicKey, fileLine string) {
	t.Helper()
	if err == nil {
		t.Fatal("mismatch accepted")
	}
	for _, want := range []string{"MISMATCH", "db.example.test:22", ssh.FingerprintSHA256(offered), fileLine} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	var m *HostKeyMismatchError
	if !errors.As(err, &m) || m.Fingerprint != ssh.FingerprintSHA256(offered) || len(m.Known) != 1 ||
		fmt.Sprintf("%s:%d", m.Known[0].File, m.Known[0].Line) != fileLine || errors.Is(err, ErrHostKeyUnknown) {
		t.Errorf("not a HostKeyMismatchError with the file and line: %#v", m)
	}
}

func TestRevokedRefused(t *testing.T) {
	key := sshxtest.NewSigner(t).PublicKey()
	hk := hostKeys(t, &fakePrompter{interactive: true, answers: []string{"yes"}},
		"@revoked * "+strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))))
	err := hk.Callback()("db.example.test:22", remote, key)
	var m *HostKeyMismatchError
	if !strings.Contains(fmt.Sprint(err), "revoked") || !errors.As(err, &m) || !m.Revoked || m.Known[0].File != hk.UserFile {
		t.Errorf("err = %v", err)
	}
}

func TestAlgorithms(t *testing.T) {
	ed, rs := sshxtest.NewSigner(t).PublicKey(), rsaKey(t).PublicKey()
	hk := hostKeys(t, nil,
		knownhosts.Line([]string{"ed.example.test"}, ed),
		knownhosts.Line([]string{"[both.example.test]:2222"}, ed),
		knownhosts.Line([]string{"[both.example.test]:2222"}, rs))
	for addr, want := range map[string][]string{
		"ed.example.test:22":      {ssh.KeyAlgoED25519},
		"both.example.test:2222":  {ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
		"unknown.example.test:22": nil,
		"ed.example.test:2222":    nil, // another port is another host
	} {
		got, err := hk.Algorithms(addr)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Algorithms(%s) = %v, %v; want %v", addr, got, err, want)
		}
	}
}

func TestRecordKeepsLinesApart(t *testing.T) {
	hk := hostKeys(t, &fakePrompter{interactive: true, answers: []string{"yes"}})
	if err := os.MkdirAll(filepath.Dir(hk.OwnFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hk.OwnFile, []byte("# no final newline"), 0o644); err != nil { //nolint:gosec // loose on purpose: record must tighten it
		t.Fatal(err)
	}
	if err := hk.Callback()("a.example.test:22", remote, sshxtest.NewSigner(t).PublicKey()); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(hk.OwnFile) //nolint:gosec // temp file
	if !strings.HasPrefix(string(got), "# no final newline\na.example.test ") {
		t.Errorf("file = %q", got)
	}
	if fi, _ := os.Stat(hk.OwnFile); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 { // Windows: no mode bits
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
}

// TestHostKeyCheckingNeverDisabled bans the call that disables host-key checking, tests included (CLAUDE.md).
func TestHostKeyCheckingNeverDisabled(t *testing.T) {
	needle := []byte("Insecure" + "IgnoreHostKey") // split, so this file does not match itself
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".agents" || d.Name() == ".claude") {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		b, err := os.ReadFile(path) //nolint:gosec // reads the repo's own sources
		if err != nil {
			t.Error(err)
			return nil
		}
		if bytes.Contains(b, needle) {
			t.Errorf("%s uses %s", path, needle)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A revoked key with no line on record still makes a readable error.
func TestMismatchErrorWithoutKnown(t *testing.T) {
	for _, e := range []*HostKeyMismatchError{{Host: "db.example.test:22", Revoked: true}, {Host: "db.example.test:22"}} {
		if msg := e.Error(); !strings.Contains(msg, "db.example.test:22") {
			t.Errorf("%+v: %q", e, msg)
		}
	}
}
