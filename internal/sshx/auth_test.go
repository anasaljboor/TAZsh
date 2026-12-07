package sshx

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// keyFile writes a fresh ed25519 key (encrypted when passphrase is set) and its
// .pub next to it, and returns the identity, the signer and the PEM bytes.
func keyFile(t *testing.T, dir, name, passphrase string) (*core.Identity, ssh.Signer, []byte) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	pemBytes := pem.EncodeToMemory(block)
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".pub", ssh.MarshalAuthorizedKey(s.PublicKey()), 0o600); err != nil {
		t.Fatal(err)
	}
	return &core.Identity{ID: "i_" + name, Name: name, KeyRef: path}, s, pemBytes
}

func TestKeyFile(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "plain", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	out, err := login(t, ts, Auth{User: "deploy", Identity: id}, "echo hi; exit 0")
	if err != nil || out != "hi\n" {
		t.Fatalf("out %q, err %v", out, err)
	}
	if _, users, _ := ts.Snapshot(); len(users) != 1 || users[0] != "deploy" {
		t.Errorf("users = %v", users)
	}
}

func TestKeyFileTildeExpanded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	id, s, _ := keyFile(t, home, "k", "")
	id.KeyRef = "~/k"
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	if _, err := login(t, ts, Auth{User: "u", Identity: id}, "true"); err != nil {
		t.Fatal(err)
	}
}

func TestEncryptedKey(t *testing.T) {
	id, s, pemBytes := keyFile(t, t.TempDir(), "enc", "right horse")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})

	p := &fakePrompter{interactive: true, answers: []string{"right horse"}}
	if _, err := login(t, ts, Auth{User: "u", Identity: id, Prompter: p}, "true"); err != nil {
		t.Fatalf("right passphrase: %v", err)
	}
	if len(p.asked) != 1 || !strings.Contains(p.asked[0], "Passphrase for "+id.KeyRef) {
		t.Errorf("asked = %q", p.asked)
	}

	p = &fakePrompter{interactive: true, answers: []string{"wrong1", "wrong2", "wrong3", "right horse"}}
	_, err := login(t, ts, Auth{User: "u", Identity: id, Prompter: p}, "true")
	if err == nil || !strings.Contains(err.Error(), "wrong passphrase") || len(p.asked) != 3 {
		t.Fatalf("three wrong: err %v, asked %d", err, len(p.asked))
	}
	for _, secret := range []string{"wrong1", "BEGIN", string(pemBytes[40:60])} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error leaks %q: %v", secret, err)
		}
	}

	_, err = login(t, ts, Auth{User: "u", Identity: id, Prompter: &fakePrompter{}}, "true")
	if err == nil || !strings.Contains(err.Error(), "no terminal") {
		t.Errorf("non-interactive: %v", err)
	}
}

func TestMissingKeyFile(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}})
	id := &core.Identity{Name: "work", KeyRef: filepath.Join(t.TempDir(), "gone")}
	_, err := login(t, ts, Auth{User: "u", Identity: id}, "true")
	if err == nil || !strings.Contains(err.Error(), `identity "work"`) || !strings.Contains(err.Error(), id.KeyRef) {
		t.Errorf("err = %v", err)
	}
}

func TestNotAKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes")
	if err := os.WriteFile(path, []byte("hello secret-looking text"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}})
	_, err := login(t, ts, Auth{User: "u", Identity: &core.Identity{Name: "n", KeyRef: path}}, "true")
	if err == nil || !strings.Contains(err.Error(), "not a private key") || strings.Contains(err.Error(), "secret-looking") {
		t.Errorf("err = %v", err)
	}
}

// serveAgent serves keyring on a unix socket. The socket lives in a short
// temp path: macOS limits socket paths to 104 bytes.
func serveAgent(t *testing.T, keys ...ssh.Signer) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	ring := agent.NewKeyring()
	for _, k := range keys {
		if err := ring.Add(agent.AddedKey{PrivateKey: rawKey(t, k)}); err != nil {
			t.Fatal(err)
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _ = agent.ServeAgent(ring, c); _ = c.Close() }()
		}
	}()
	return sock
}

// rawKeys keeps the private key behind each test signer, for the agent keyring.
var rawKeys = map[string]ed25519.PrivateKey{}

func rawKey(t *testing.T, s ssh.Signer) ed25519.PrivateKey {
	t.Helper()
	k, ok := rawKeys[string(s.PublicKey().Marshal())]
	if !ok {
		t.Fatal("rawKey: signer not made by agentKey")
	}
	return k
}

func agentKey(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	rawKeys[string(s.PublicKey().Marshal())] = priv
	return s
}

func TestAgentWithoutReadingKeyFile(t *testing.T) {
	k := agentKey(t)
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{k.PublicKey()}})
	// The identity's key file does not exist: reading it would fail the login.
	id := &core.Identity{Name: "work", KeyRef: filepath.Join(t.TempDir(), "never-read")}
	if _, err := login(t, ts, Auth{User: "u", Identity: id, AgentSocket: serveAgent(t, k)}, "true"); err != nil {
		t.Fatal(err)
	}
}

func TestAgentOffersOnlyIdentityKey(t *testing.T) {
	other, mine := agentKey(t), agentKey(t)
	dir := t.TempDir()
	id := &core.Identity{Name: "mine", KeyRef: filepath.Join(dir, "mine")}
	if err := os.WriteFile(id.KeyRef+".pub", ssh.MarshalAuthorizedKey(mine.PublicKey()), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{mine.PublicKey()}})
	if _, err := login(t, ts, Auth{User: "u", Identity: id, AgentSocket: serveAgent(t, other, mine)}, "true"); err != nil {
		t.Fatal(err)
	}
	tried, _, _ := ts.Snapshot()
	if len(tried) != 1 || !bytes.Equal(tried[0], mine.PublicKey().Marshal()) {
		t.Errorf("server saw %d keys, want only the identity's", len(tried))
	}
}

func TestAgentOtherKeysNotOffered(t *testing.T) {
	// The identity's key is not in the agent: its other keys must not use up the server's tries.
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	sock := serveAgent(t, agentKey(t), agentKey(t), agentKey(t))
	if _, err := login(t, ts, Auth{User: "u", Identity: id, AgentSocket: sock}, "true"); err != nil {
		t.Fatal(err)
	}
	if tried, _, _ := ts.Snapshot(); len(tried) != 1 || !bytes.Equal(tried[0], s.PublicKey().Marshal()) {
		t.Errorf("server saw %d keys, want only the identity's", len(tried))
	}
}

func TestDeadAgentSkipped(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	if _, err := login(t, ts, Auth{User: "u", Identity: id, AgentSocket: filepath.Join(t.TempDir(), "none.sock")}, "true"); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordFallback(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{Password: "hunter2"})
	p := &fakePrompter{interactive: true, answers: []string{"nope", "hunter2"}}
	if _, err := login(t, ts, Auth{User: "u", Host: "db-1", Prompter: p}, "true"); err != nil {
		t.Fatal(err)
	}
	if len(p.asked) != 2 || p.asked[0] != "Password for u@db-1: " {
		t.Errorf("asked = %q", p.asked)
	}

	p = &fakePrompter{}
	if _, err := login(t, ts, Auth{User: "u", Prompter: p}, "true"); err == nil || len(p.asked) != 0 {
		t.Errorf("non-interactive: err %v, asked %d", err, len(p.asked))
	}
}

func TestKeyboardInteractive(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{Keyboard: "424242"})
	p := &fakePrompter{interactive: true, answers: []string{"424242"}}
	if _, err := login(t, ts, Auth{User: "u", Host: "h", Prompter: p}, "true"); err != nil {
		t.Fatal(err)
	}
	if len(p.asked) != 1 || p.asked[0] != "(u@h) Code: " {
		t.Errorf("asked = %q", p.asked)
	}
}

// Server text is escaped and names the hop that sent it, so a jump host can neither
// drive the terminal nor pass its question off as the target's. The instruction is
// shown without reading a line.
func TestKeyboardInteractiveServerText(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{Keyboard: "424242",
		Instruction: "\x1b[2JEnter your\npassword", Question: "\x1b]0;x\x07\nPassword for alice@db-1: "})
	p := &fakePrompter{interactive: true, answers: []string{"424242"}}
	if _, err := login(t, ts, Auth{User: "u", Host: "bastion", Prompter: p}, "true"); err != nil {
		t.Fatal(err)
	}
	if want := []string{`(u@bastion) \x1b]0;x\x07\x0aPassword for alice@db-1: `}; !slices.Equal(p.asked, want) {
		t.Errorf("asked = %q, want %q", p.asked, want)
	}
	// Every line is labelled: an unlabelled second line could pass for TAZsh's own text.
	if want := []string{"(u@bastion) \\x1b[2JEnter your\n(u@bastion) password\n"}; !slices.Equal(p.told, want) {
		t.Errorf("told = %q, want %q", p.told, want)
	}
}

// A stalled agent is given up after Timeout, and the key file still logs in.
func TestStalledAgentTimesOut(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	done := make(chan error, 1)
	go func() {
		_, err := login(t, ts, Auth{User: "u", Identity: id, AgentSocket: stalledAgent(t), Timeout: 200 * time.Millisecond}, "true")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login hung on a stalled agent")
	}
}

// stalledAgent accepts connections and never answers.
func stalledAgent(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "a.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}

func TestThreePasswordTriesThenStop(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{Password: "hunter2"})
	p := &fakePrompter{interactive: true, answers: []string{"a", "b", "c", "hunter2"}}
	if _, err := login(t, ts, Auth{User: "u", Prompter: p}, "true"); err == nil || len(p.asked) != 3 {
		t.Errorf("err %v, asked %d", err, len(p.asked))
	}
}

// A server that rejects every public key: agent key, then key file, then (when interactive) a password.
func TestRejectedKeys(t *testing.T) {
	newID := func(t *testing.T) (*core.Identity, []byte) {
		id, _, pemBytes := keyFile(t, t.TempDir(), "id_ed25519", "")
		// No .pub: the agent offers all its keys, like a key that is not installed on the server yet.
		if err := os.Remove(id.KeyRef + ".pub"); err != nil {
			t.Fatal(err)
		}
		return id, pemBytes
	}

	t.Run("non-interactive ends with a clean error", func(t *testing.T) {
		ts := sshxtest.New(t, sshxtest.Options{Password: "hunter2"})
		id, pemBytes := newID(t)
		_, err := login(t, ts, Auth{User: "tazsh", Identity: id, AgentSocket: serveAgent(t, agentKey(t)), Prompter: &fakePrompter{}}, "true")
		want := "authentication failed for tazsh (tried: ssh-agent, key " + id.KeyRef + " (identity id_ed25519))"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v\nwant it to contain %q", err, want)
		}
		if tried, _, _ := ts.Snapshot(); len(tried) != 2 {
			t.Errorf("server saw %d keys, want agent key + key file", len(tried))
		}
		for _, secret := range []string{"BEGIN", string(pemBytes[40:60])} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks key material: %v", err)
			}
		}
	})

	t.Run("interactive falls back to a password", func(t *testing.T) {
		ts := sshxtest.New(t, sshxtest.Options{Password: "hunter2"})
		id, _ := newID(t)
		p := &fakePrompter{interactive: true, answers: []string{"hunter2"}}
		if _, err := login(t, ts, Auth{User: "tazsh", Host: "h", Identity: id, AgentSocket: serveAgent(t, agentKey(t)), Prompter: p}, "true"); err != nil {
			t.Fatal(err)
		}
		if len(p.asked) != 1 || p.asked[0] != "Password for tazsh@h: " {
			t.Errorf("asked = %q", p.asked)
		}
	})
}

// sshd without PAM lists keyboard-interactive but fails it before asking anything:
// x/crypto reports that as "unexpected message type 51 (expected 60)". It must not reach the user.
func TestKeyboardFailsAtOnce(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{KeyboardNoDevices: true})
	id, _, _ := keyFile(t, t.TempDir(), "k", "")
	p := &fakePrompter{interactive: true}
	_, err := login(t, ts, Auth{User: "u", Identity: id, Prompter: p}, "true")
	want := "authentication failed for u (tried: key " + id.KeyRef + " (identity k), keyboard-interactive)"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v\nwant it to contain %q", err, want)
	}
}
