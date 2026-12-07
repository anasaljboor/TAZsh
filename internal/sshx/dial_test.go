package sshx

import (
	"context"
	"errors"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// hop is the resolved config of a host served by ts.
func hop(t *testing.T, addr, hostID, user string, id *core.Identity) core.EffectiveConfig {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := strconv.Atoi(port)
	return core.EffectiveConfig{HostID: hostID, Address: host, Port: p, User: user, Identity: id}
}

// knownLine records ts's host key for its address.
func knownLine(ts *sshxtest.Server, key ssh.PublicKey) string {
	return knownhosts.Line([]string{knownhosts.Normalize(ts.Addr)}, key)
}

// silentListener accepts TCP connections and never says anything.
func silentListener(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns = append(conns, c)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}

// noLeaks fails if goroutines started after baseline outlive the test's cleanup.
func noLeaks(t *testing.T) {
	t.Helper()
	base := runtime.NumGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(3 * time.Second)
		for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if n := runtime.NumGoroutine(); n > base {
			buf := make([]byte, 1<<16)
			t.Errorf("%d goroutines left over:\n%s", n-base, buf[:runtime.Stack(buf, true)])
		}
	})
}

func run(t *testing.T, c *Client, cmd string) (string, int) {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	out, err := s.Output(cmd)
	var exit *ssh.ExitError
	switch {
	case errors.As(err, &exit):
		return string(out), exit.ExitStatus()
	case err != nil:
		t.Fatal(err)
	}
	return string(out), 0
}

func TestDialDirect(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	hk := hostKeys(t, nil, knownLine(ts, ts.HostKey.PublicKey()))
	c, err := Dial(context.Background(), hop(t, ts.Addr, "h_db", "deploy", id), Options{HostKeys: hk})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if out, code := run(t, c, "echo ok; exit 3"); out != "ok\n" || code != 3 {
		t.Errorf("out %q, exit %d", out, code)
	}
}

func TestDialJumpChain(t *testing.T) {
	jid, js, _ := keyFile(t, t.TempDir(), "jump", "")
	tid, tsig, _ := keyFile(t, t.TempDir(), "target", "")
	jump := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{js.PublicKey()}, Forward: true})
	target := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{tsig.PublicKey()}})
	hk := hostKeys(t, nil, knownLine(jump, jump.HostKey.PublicKey()), knownLine(target, target.HostKey.PublicKey()))

	cfg := hop(t, target.Addr, "h_db", "deploy", tid)
	cfg.JumpChain = []core.EffectiveConfig{hop(t, jump.Addr, "h_bastion", "jumper", jid)}
	names := map[string]string{"h_db": "acme / prod / db-1", "h_bastion": "acme / bastion"}
	c, err := Dial(context.Background(), cfg, Options{HostKeys: hk, Name: func(id string) string { return names[id] }})
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := run(t, c, "echo through"); out != "through\n" {
		t.Errorf("out %q", out)
	}
	_ = c.Close()
	if _, users, _ := jump.Snapshot(); len(users) != 1 || users[0] != "jumper" {
		t.Errorf("jump users = %v", users)
	}
	if _, users, _ := target.Snapshot(); len(users) != 1 || users[0] != "deploy" {
		t.Errorf("target users = %v", users)
	}

	// Hop 2 refuses the login: the error names hop 2.
	cfg.Identity = jid
	_, err = Dial(context.Background(), cfg, Options{HostKeys: hk, Name: func(id string) string { return names[id] }})
	if err == nil || !strings.Contains(err.Error(), "target (acme / prod / db-1, "+target.Addr+")") {
		t.Errorf("hop 2 error: %v", err)
	}
	// Hop 1's host key is unknown: the error names jump 1/1.
	_, err = Dial(context.Background(), cfg, Options{HostKeys: hostKeys(t, nil), Name: func(id string) string { return names[id] }})
	if err == nil || !strings.HasPrefix(err.Error(), "jump 1/1 (acme / bastion, "+jump.Addr+"): handshake:") {
		t.Errorf("hop 1 error: %v", err)
	}
}

func TestNoFalseMismatchWithSecondKeyType(t *testing.T) {
	ed, rs := sshxtest.NewSigner(t), rsaKey(t)
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}, HostKeys: []ssh.Signer{rs, ed}})
	for name, recorded := range map[string]ssh.PublicKey{"ed25519 on record": ed.PublicKey(), "rsa on record": rs.PublicKey()} {
		t.Run(name, func(t *testing.T) {
			hk := hostKeys(t, nil, knownLine(ts, recorded))
			c, err := Dial(context.Background(), hop(t, ts.Addr, "h", "u", id), Options{HostKeys: hk})
			if err != nil {
				t.Fatal(err)
			}
			_ = c.Close()
		})
	}
}

func TestDialHostKeyMismatchStops(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	p := &fakePrompter{interactive: true, answers: []string{"yes"}}
	hk := hostKeys(t, p, knownLine(ts, sshxtest.NewSigner(t).PublicKey()))
	_, err := Dial(context.Background(), hop(t, ts.Addr, "h", "u", id), Options{HostKeys: hk, Prompter: p})
	if err == nil || !strings.Contains(err.Error(), "MISMATCH") || len(p.asked) != 0 {
		t.Errorf("err %v, asked %d", err, len(p.asked))
	}
	if _, users, _ := ts.Snapshot(); len(users) != 0 {
		t.Error("logged in despite the mismatch")
	}
}

func TestDialContextCancel(t *testing.T) {
	noLeaks(t)
	jid, js, _ := keyFile(t, t.TempDir(), "jump", "")
	jump := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{js.PublicKey()}, Forward: true})
	silent := silentListener(t)
	hk := hostKeys(t, nil, knownLine(jump, jump.HostKey.PublicKey()))

	cfg := hop(t, silent, "h_db", "u", nil)
	cfg.JumpChain = []core.EffectiveConfig{hop(t, jump.Addr, "h_bastion", "jumper", jid)}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	_, err := Dial(ctx, cfg, Options{HostKeys: hk})
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("returned after %s", d)
	}
}

// A cancel that lands after the last handshake and before Dial returns is
// reported as the cancel, with the chain closed, instead of racing Dial for its fields.
func TestDialCancelledAsItReturns(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	inner, cancel := context.WithCancel(context.Background())
	defer cancel()
	armed := new(atomic.Bool)
	p := armingPrompter{&fakePrompter{interactive: true, answers: []string{"yes"}}, armed}
	c, err := Dial(lateCancel{inner, armed}, hop(t, ts.Addr, "h", "u", id), Options{HostKeys: hostKeys(t, p)})
	if c != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("client %p, err %v", c, err)
	}
}

// lateCancel is a context that reads as cancelled once armed is set.
type lateCancel struct {
	context.Context
	armed *atomic.Bool
}

var closedDone = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func (c lateCancel) Done() <-chan struct{} {
	if c.armed.Load() {
		return closedDone
	}
	return c.Context.Done()
}

func (c lateCancel) Err() error {
	if c.armed.Load() {
		return context.Canceled
	}
	return c.Context.Err() //nolint:wrapcheck // a context passes its own error through
}

// armingPrompter arms the context when the host-key question is answered:
// the handshake is under way by then, so the cancel is only seen at its end.
type armingPrompter struct {
	*fakePrompter
	armed *atomic.Bool
}

func (p armingPrompter) ConfirmHostKey(q Question) (bool, error) {
	defer p.armed.Store(true)
	return p.fakePrompter.ConfirmHostKey(q)
}

func TestDialTimeout(t *testing.T) {
	noLeaks(t)
	_, err := Dial(context.Background(), hop(t, silentListener(t), "h", "u", nil),
		Options{HostKeys: hostKeys(t, nil), Timeout: 200 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out after 200ms") {
		t.Errorf("err = %v", err)
	}
}

func TestPromptPausesTimeout(t *testing.T) {
	ts := sshxtest.New(t, sshxtest.Options{Password: "pw"})
	p := &slowPrompter{fakePrompter{interactive: true, answers: []string{"yes", "pw"}}, 300 * time.Millisecond}
	hk := hostKeys(t, p)
	c, err := Dial(context.Background(), hop(t, ts.Addr, "h", "u", nil),
		Options{HostKeys: hk, Prompter: p, Timeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatalf("slow answers timed out: %v", err)
	}
	_ = c.Close()
}

// slowPrompter takes longer to answer than the dial timeout.
type slowPrompter struct {
	fakePrompter
	delay time.Duration
}

func (p *slowPrompter) Prompt(q Question) ([]byte, error) {
	time.Sleep(p.delay)
	return p.fakePrompter.Prompt(q)
}

func (p *slowPrompter) ConfirmHostKey(q Question) (bool, error) {
	time.Sleep(p.delay)
	return p.fakePrompter.ConfirmHostKey(q)
}

func TestCloseLeavesNoGoroutines(t *testing.T) {
	jid, js, _ := keyFile(t, t.TempDir(), "jump", "")
	tid, tsig, _ := keyFile(t, t.TempDir(), "target", "")
	jump := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{js.PublicKey()}, Forward: true})
	target := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{tsig.PublicKey()}})
	hk := hostKeys(t, nil, knownLine(jump, jump.HostKey.PublicKey()), knownLine(target, target.HostKey.PublicKey()))
	noLeaks(t)

	cfg := hop(t, target.Addr, "h_db", "deploy", tid)
	cfg.JumpChain = []core.EffectiveConfig{hop(t, jump.Addr, "h_bastion", "jumper", jid)}
	c, err := Dial(context.Background(), cfg, Options{HostKeys: hk})
	if err != nil {
		t.Fatal(err)
	}
	run(t, c, "true")
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

func TestContextCancelAfterDialCloses(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	ctx, cancel := context.WithCancel(context.Background())
	c, err := Dial(ctx, hop(t, ts.Addr, "h", "u", id), Options{HostKeys: hostKeys(t, nil, knownLine(ts, ts.HostKey.PublicKey()))})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	waitClosed(t, c)
}

func waitClosed(t *testing.T, c *Client) {
	t.Helper()
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("connection still open")
	}
}

func TestKeepAliveLost(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}, Requests: map[string]glider.RequestHandler{
		"keepalive@openssh.com": func(glider.Context, *glider.Server, *ssh.Request) (bool, []byte) {
			<-release // never answers while the test runs
			return true, nil
		},
	}})
	c, err := Dial(context.Background(), hop(t, ts.Addr, "h", "u", id),
		Options{HostKeys: hostKeys(t, nil, knownLine(ts, ts.HostKey.PublicKey())), KeepAlive: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, c)
	if err := c.Err(); err == nil || !strings.Contains(err.Error(), "keepalive") {
		t.Errorf("Err = %v", err)
	}
}

func TestKeepAliveAnswered(t *testing.T) {
	id, s, _ := keyFile(t, t.TempDir(), "k", "")
	ts := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{s.PublicKey()}})
	c, err := Dial(context.Background(), hop(t, ts.Addr, "h", "u", id),
		Options{HostKeys: hostKeys(t, nil, knownLine(ts, ts.HostKey.PublicKey())), KeepAlive: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if out, _ := run(t, c, "echo alive"); out != "alive\n" || c.Err() != nil {
		t.Errorf("out %q, Err %v", out, c.Err())
	}
	_ = c.Close()
}

func TestDialNeedsHostKeys(t *testing.T) {
	if _, err := Dial(context.Background(), core.EffectiveConfig{}, Options{}); err == nil {
		t.Error("Dial without HostKeys succeeded")
	}
}

// A prompt after the handshake (the timer is already stopped) must not re-arm the timer that closes the connection.
func TestPausedPromptDoesNotRearmAfterHandshake(t *testing.T) {
	for _, running := range []bool{true, false} {
		var fired atomic.Bool
		timer := time.AfterFunc(30*time.Millisecond, func() { fired.Store(true) })
		if !running {
			timer.Stop()
		}
		p := pausing(&fakePrompter{interactive: true, answers: []string{"yes", "pw"}}, timer, 30*time.Millisecond)
		if _, err := p.ConfirmHostKey(Question{Kind: PromptHostKey}); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Prompt(Question{Kind: PromptPassword}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if fired.Load() != running {
			t.Errorf("timer running before the prompts = %v: fired = %v", running, fired.Load())
		}
	}
}
