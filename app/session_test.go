package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"google.golang.org/protobuf/proto"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

// sshTest is an App with one host, db-1 (identity k, user deploy), served in-process.
type sshTest struct {
	a       *App
	srv     *sshxtest.Server
	known   string // TAZsh's own known_hosts
	keyFile string
	events  chan *pb.Event
}

// serve starts a server for opt and an App whose catalog points at it. With trusted,
// the server's host key is already on record. Keys in opt default to the identity's key.
func serve(t *testing.T, opt sshxtest.Options, trusted bool) *sshTest {
	t.Helper()
	dir := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	st := &sshTest{known: filepath.Join(dir, "known_hosts"), keyFile: filepath.Join(dir, "id_test"), events: make(chan *pb.Event, 4096)}
	if err := os.WriteFile(st.keyFile, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	if opt.Keys == nil {
		signer, err := ssh.NewSignerFromKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		opt.Keys = []ssh.PublicKey{signer.PublicKey()}
	}
	st.srv = sshxtest.New(t, opt)
	if trusted {
		line := knownhosts.Line([]string{knownhosts.Normalize(st.srv.Addr)}, st.srv.HostKey.PublicKey()) + "\n"
		if err := os.WriteFile(st.known, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st.a = newApp(t, dir)
	host, port, _ := net.SplitHostPort(st.srv.Addr)
	p, _ := strconv.Atoi(port)
	must(st.a.AddIdentity(ctx, &pb.AddIdentityRequest{Identity: &pb.IdentityPatch{Name: ptr("k"), KeyRef: ptr(st.keyFile)}}))(t)
	must(st.a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("db-1"), Address: ptr(host),
		Settings: &pb.SettingsPatch{User: ptr("deploy"), Port: ptr(int32(p)), IdentityRef: ptr("k")}}}))(t) //nolint:gosec // a test port fits
	t.Cleanup(st.a.Subscribe(func(e *pb.Event) { st.events <- e }))
	return st
}

// open runs session.open through Call, so every error is also checked across the encoding.
func (st *sshTest) open(t *testing.T, req *pb.SessionOpenRequest) (string, *Error) {
	t.Helper()
	in, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	out, err := st.a.Call(ctx, "session.open", in)
	if err != nil {
		got := &pb.Error{}
		if uerr := proto.Unmarshal(out, got); uerr != nil || !proto.Equal(got, asError(err).Proto()) {
			t.Fatalf("error does not survive Call: %v / %v", got, err)
		}
		return "", asError(err)
	}
	resp := &pb.SessionOpenResponse{}
	if err := proto.Unmarshal(out, resp); err != nil {
		t.Fatal(err)
	}
	return resp.GetSessionId(), nil
}

// until collects events until one makes done true, and returns that one and the output before it.
func (st *sshTest) until(t *testing.T, done func(*pb.Event) bool) (*pb.Event, []*pb.SessionData) {
	t.Helper()
	var data []*pb.SessionData
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-st.events:
			if done(e) {
				return e, data
			}
			if d := e.GetSessionData(); d != nil {
				data = append(data, d)
			}
		case <-timeout:
			t.Fatalf("event not seen; output so far %q", joined(data))
		}
	}
}

func isClosed(e *pb.Event) bool { return e.GetSessionClosed() != nil }

func joined(data []*pb.SessionData) string {
	var b bytes.Buffer
	for _, d := range data {
		b.Write(d.GetData())
	}
	return b.String()
}

func TestSessionOutputInOrder(t *testing.T) {
	st := serve(t, sshxtest.Options{}, true)
	id, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: `read line; echo "got $line"; seq 1 20000; exit 7`})
	if err != nil {
		t.Fatal(err)
	}
	must(st.a.SessionInput(ctx, &pb.SessionInputRequest{SessionId: id, Data: []byte("hi\n")}))(t)
	e, data := st.until(t, isClosed)
	var want strings.Builder
	want.WriteString("got hi\n")
	for i := 1; i <= 20000; i++ {
		fmt.Fprintln(&want, i)
	}
	if got := joined(data); got != want.String() {
		t.Errorf("output differs: %d bytes, want %d", len(got), want.Len())
	}
	if len(data) < 2 {
		t.Errorf("%d output events: want batches", len(data))
	}
	for _, d := range data {
		if len(d.GetData()) > batchSize+32<<10 { // one write past the limit at most (x/crypto writes up to 32 KiB)
			t.Errorf("batch of %d bytes", len(d.GetData()))
		}
	}
	c := e.GetSessionClosed()
	if c.GetSessionId() != id || c.GetReason() != pb.CloseReason_CLOSE_REASON_EXITED || c.GetExitCode() != 7 {
		t.Errorf("closed: %v", c)
	}
	if _, err := st.a.SessionInput(ctx, &pb.SessionInputRequest{SessionId: id}); code(t, err) != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("input after the end: %v", err)
	}
}

func TestSessionResize(t *testing.T) {
	st := serve(t, sshxtest.Options{Shell: func(s glider.Session) {
		p, winCh, _ := s.Pty()
		_, _ = fmt.Fprintf(s, "start %s %dx%d;", p.Term, p.Window.Width, p.Window.Height)
		for w := range winCh {
			if w.Width == 120 {
				_, _ = fmt.Fprintf(s, "resized %dx%d", w.Width, w.Height)
				_ = s.Exit(0)
				return
			}
		}
	}}, true)
	id, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Pty: true, Term: "vt100", Size: &pb.TerminalSize{Cols: 100, Rows: 30}})
	if err != nil {
		t.Fatal(err)
	}
	st.until(t, func(e *pb.Event) bool { return strings.HasPrefix(string(e.GetSessionData().GetData()), "start") })
	must(st.a.ResizeSession(ctx, &pb.SessionResizeRequest{SessionId: id, Size: &pb.TerminalSize{Cols: 120, Rows: 40}}))(t)
	e, data := st.until(t, isClosed)
	if joined(data) != "resized 120x40" || e.GetSessionClosed().GetReason() != pb.CloseReason_CLOSE_REASON_EXITED {
		t.Errorf("output %q, %v", joined(data), e)
	}
}

func TestSessionClose(t *testing.T) {
	st := serve(t, sshxtest.Options{}, true)
	id, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "sleep 10"})
	if err != nil {
		t.Fatal(err)
	}
	must(st.a.CloseSession(ctx, &pb.SessionCloseRequest{SessionId: id}))(t)
	if e, _ := st.until(t, isClosed); e.GetSessionClosed().GetReason() != pb.CloseReason_CLOSE_REASON_CLOSED {
		t.Errorf("closed: %v", e)
	}
	for name, call := range map[string]func() error{
		"input":  func() error { _, err := st.a.SessionInput(ctx, &pb.SessionInputRequest{SessionId: id}); return err },
		"resize": func() error { _, err := st.a.ResizeSession(ctx, &pb.SessionResizeRequest{SessionId: id}); return err },
		"close":  func() error { _, err := st.a.CloseSession(ctx, &pb.SessionCloseRequest{SessionId: id}); return err },
	} {
		if err := call(); code(t, err) != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
			t.Errorf("%s on a closed session: %v", name, err)
		}
	}
}

func TestSessionConnectionLost(t *testing.T) {
	st := serve(t, sshxtest.Options{Shell: func(s glider.Session) {
		_ = s.Context().Value(glider.ContextKeyConn).(*ssh.ServerConn).Close() //nolint:forcetypeassert // glider stores the conn
	}}, true)
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1"}); err != nil {
		t.Fatal(err)
	}
	e, _ := st.until(t, isClosed)
	c := e.GetSessionClosed()
	if c.GetReason() != pb.CloseReason_CLOSE_REASON_CONNECTION_LOST || c.GetExitCode() != 255 ||
		c.GetError().GetCode() != pb.ErrorCode_ERROR_CODE_CONNECTION_LOST || c.GetError().GetMessage() != "connection to db-1 lost" {
		t.Errorf("closed: %v", c)
	}
}

func TestSessionUnknownHostKey(t *testing.T) {
	confirm := func(q *pb.PromptAsk) *pb.PromptAnswer {
		return &pb.PromptAnswer{ConfirmFingerprint: q.GetHostKey().GetFingerprint(), Answer: []byte("no")} // answer bytes are ignored
	}
	for _, tt := range []struct {
		name    string
		answer  func(*pb.PromptAsk) *pb.PromptAnswer // nil: not interactive
		trusted bool
	}{
		{"confirmed", confirm, true},
		{"wrong fingerprint", func(q *pb.PromptAsk) *pb.PromptAnswer {
			return &pb.PromptAnswer{ConfirmFingerprint: q.GetHostKey().GetFingerprint() + "x"}
		}, false},
		{"empty", func(*pb.PromptAsk) *pb.PromptAnswer { return &pb.PromptAnswer{} }, false},
		{"yes bytes only", func(*pb.PromptAsk) *pb.PromptAnswer { return &pb.PromptAnswer{Answer: []byte("yes")} }, false},
		{"cancel", func(q *pb.PromptAsk) *pb.PromptAnswer { a := confirm(q); a.Cancel = true; return a }, false},
		{"not interactive", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := serve(t, sshxtest.Options{}, false)
			var asked []*pb.PromptAsk
			st.a.Subscribe(func(e *pb.Event) {
				if q := e.GetPromptAsk(); q != nil {
					asked = append(asked, q)
					if err := st.a.Respond(q.GetPromptId(), tt.answer(q)); err != nil {
						t.Error(err)
					}
				}
			})
			_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: tt.answer != nil})
			_, statErr := os.Stat(st.known)
			if tt.trusted {
				if err != nil || statErr != nil {
					t.Fatalf("open: %v; known_hosts: %v", err, statErr)
				}
				st.until(t, isClosed)
			} else if err == nil || err.Code != pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN || statErr == nil {
				t.Fatalf("open: %v; known_hosts: %v", err, statErr)
			}
			if tt.answer == nil {
				if len(asked) != 0 {
					t.Errorf("asked %d questions", len(asked))
				}
				return
			}
			fp := ssh.FingerprintSHA256(st.srv.HostKey.PublicKey())
			if len(asked) != 1 || asked[0].GetKind() != pb.PromptKind_PROMPT_KIND_HOST_KEY || asked[0].GetHostKey().GetFingerprint() != fp ||
				!strings.Contains(asked[0].GetMessage(), fp) || asked[0].GetSecret() {
				t.Errorf("asked %v", asked)
			}
			if err := st.a.Respond(asked[0].GetPromptId(), confirm(asked[0])); code(t, err) != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
				t.Errorf("second answer: %v", err)
			}
		})
	}
}

// A confirmation names one fingerprint: the one prompt B showed does not trust the key prompt A asks about.
func TestSessionHostKeyConfirmationIsBound(t *testing.T) {
	st := serve(t, sshxtest.Options{}, false)
	other := sshxtest.New(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}})
	host, port, _ := net.SplitHostPort(other.Addr)
	p, _ := strconv.Atoi(port)
	must(st.a.AddHost(ctx, &pb.AddHostRequest{Host: &pb.HostPatch{Name: ptr("db-2"), Address: ptr(host),
		Settings: &pb.SettingsPatch{Port: ptr(int32(p))}}}))(t) //nolint:gosec // a test port fits
	var shownB string
	st.a.Subscribe(func(e *pb.Event) {
		q := e.GetPromptAsk()
		if q == nil {
			return
		}
		ans := &pb.PromptAnswer{Cancel: true}
		if shownB != "" {
			ans = &pb.PromptAnswer{ConfirmFingerprint: shownB}
		}
		shownB = q.GetHostKey().GetFingerprint()
		if err := st.a.Respond(q.GetPromptId(), ans); err != nil {
			t.Error(err)
		}
	})
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-2", Interactive: true}); err == nil {
		t.Fatal("db-2 trusted on cancel")
	}
	_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true})
	if _, statErr := os.Stat(st.known); err == nil || err.Code != pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN || statErr == nil {
		t.Fatalf("open: %v; known_hosts: %v", err, statErr)
	}
}

// confirm_fingerprint belongs to host-key prompts only: on a password prompt it is refused, the
// password wiped, and the prompt still waits for a proper answer.
func TestRespondConfirmOnPasswordPrompt(t *testing.T) {
	st := serve(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}, Password: "pw"}, true)
	st.a.Subscribe(func(e *pb.Event) {
		q := e.GetPromptAsk()
		if q == nil {
			return
		}
		bad := &pb.PromptAnswer{Answer: []byte("pw"), ConfirmFingerprint: "SHA256:x"}
		if err := st.a.Respond(q.GetPromptId(), bad); code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || asError(err).Field != "confirm_fingerprint" {
			t.Errorf("respond: %v", err)
		}
		if !bytes.Equal(bad.GetAnswer(), make([]byte, 2)) {
			t.Errorf("answer kept: %q", bad.GetAnswer())
		}
		if err := st.a.Respond(q.GetPromptId(), &pb.PromptAnswer{Answer: []byte("pw")}); err != nil {
			t.Error(err)
		}
	})
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true}); err != nil {
		t.Fatal(err)
	}
	st.until(t, isClosed)
}

func TestPromptIDs(t *testing.T) {
	seen := map[string]bool{}
	var prev *big.Int
	for range 1000 {
		id := newPromptID()
		n, ok := new(big.Int).SetString(id, 16)
		if len(id) != 32 || !ok || seen[id] {
			t.Fatalf("prompt ID %q: want 32 hex characters, unique", id)
		}
		if prev != nil && new(big.Int).Sub(n, prev).CmpAbs(big.NewInt(1000)) <= 0 {
			t.Fatalf("prompt IDs %x and %x are sequential", prev, n)
		}
		seen[id], prev = true, n
	}
}

func TestSessionHostKeyMismatch(t *testing.T) {
	st := serve(t, sshxtest.Options{}, false)
	other := sshxtest.NewSigner(t).PublicKey()
	if err := os.WriteFile(st.known, []byte(knownhosts.Line([]string{knownhosts.Normalize(st.srv.Addr)}, other)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompted := false
	st.a.Subscribe(func(e *pb.Event) { prompted = prompted || e.GetPromptAsk() != nil })
	_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Interactive: true})
	if err == nil || err.Code != pb.ErrorCode_ERROR_CODE_HOST_KEY_MISMATCH {
		t.Fatalf("open: %v", err)
	}
	want := &pb.HostKeyMismatch{Host: st.srv.Addr, Type: ssh.KeyAlgoED25519, Fingerprint: ssh.FingerprintSHA256(st.srv.HostKey.PublicKey()),
		Known: []*pb.KnownKey{{File: st.known, Line: 1, Type: ssh.KeyAlgoED25519, Fingerprint: ssh.FingerprintSHA256(other)}}}
	if !proto.Equal(err.Mismatch, want) || prompted || !strings.HasPrefix(err.Message, "connect db-1: target (db-1, "+st.srv.Addr+"): ") {
		t.Errorf("err %v\nmismatch %v\nprompted %v", err, err.Mismatch, prompted)
	}
}

func TestSessionAuthFailed(t *testing.T) {
	st := serve(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}}, true)
	_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1"})
	if err == nil || err.Code != pb.ErrorCode_ERROR_CODE_AUTH_FAILED {
		t.Fatalf("open: %v", err)
	}
	if want := []string{"key " + st.keyFile + " (identity k)"}; !slices.Equal(err.Tried, want) {
		t.Errorf("tried %q, want %q", err.Tried, want)
	}
	key, rerr := os.ReadFile(st.keyFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	b, _ := pem.Decode(key)
	encoded, _ := proto.Marshal(err.Proto())
	if bytes.Contains(encoded, b.Bytes[len(b.Bytes)-40:]) || strings.Contains(err.Message, "PRIVATE KEY") {
		t.Error("the error carries key material")
	}
}

func TestCloseEndsSessions(t *testing.T) {
	st := serve(t, sshxtest.Options{}, true)
	runtime.GC()
	before := runtime.NumGoroutine()
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "sleep 10"}); err != nil {
		t.Fatal(err)
	}
	if err := st.a.Close(); err != nil {
		t.Fatal(err)
	}
	select { // Close waited: the event is already there
	case e := <-st.events:
		if e.GetSessionClosed().GetReason() != pb.CloseReason_CLOSE_REASON_CLOSED {
			t.Errorf("event %v", e)
		}
	default:
		t.Fatal("no SessionClosed by the time Close returned")
	}
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1"}); err == nil || err.Code != pb.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Errorf("open after Close: %v", err)
	}
	// The server's side of the connection winds down on its own time: wait for it, briefly.
	for i := 0; runtime.NumGoroutine() > before; i++ {
		if i == 200 {
			buf := make([]byte, 1<<16)
			t.Fatalf("%d goroutines, %d before:\n%s", runtime.NumGoroutine(), before, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A password question is a PASSWORD prompt marked secret, so a front end never shows what is typed.
func TestSessionPasswordPrompt(t *testing.T) {
	st := serve(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}, Password: "pw"}, true)
	var asked []*pb.PromptAsk
	st.a.Subscribe(func(e *pb.Event) {
		if q := e.GetPromptAsk(); q != nil {
			asked = append(asked, q)
			if err := st.a.Respond(q.GetPromptId(), &pb.PromptAnswer{Answer: []byte("pw")}); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true}); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.until(t, isClosed); e.GetSessionClosed().GetReason() != pb.CloseReason_CLOSE_REASON_EXITED {
		t.Errorf("closed: %v", e)
	}
	if len(asked) != 1 || asked[0].GetKind() != pb.PromptKind_PROMPT_KIND_PASSWORD || !asked[0].GetSecret() ||
		asked[0].GetMessage() != "Password for deploy@db-1: " {
		t.Errorf("asked %v", asked)
	}
}

// An answer that comes too late is refused and wiped: it may be a password.
func TestRespondUnknownPromptClearsAnswer(t *testing.T) {
	ans := &pb.PromptAnswer{Answer: []byte("hunter2")}
	if err := newApp(t, t.TempDir()).Respond("p1", ans); code(t, err) != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("err = %v", err)
	}
	if !bytes.Equal(ans.GetAnswer(), make([]byte, 7)) {
		t.Errorf("answer kept: %q", ans.GetAnswer())
	}
}

// A front end that rewrites the PromptAsk it was given cannot change the fingerprint being compared.
func TestSessionHostKeyAskRewritten(t *testing.T) {
	st := serve(t, sshxtest.Options{}, false)
	st.a.Subscribe(func(e *pb.Event) {
		if q := e.GetPromptAsk(); q != nil {
			q.HostKey.Fingerprint = "SHA256:forged"
			if err := st.a.Respond(q.GetPromptId(), &pb.PromptAnswer{ConfirmFingerprint: "SHA256:forged"}); err != nil {
				t.Error(err)
			}
		}
	})
	_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true})
	if _, statErr := os.Stat(st.known); err == nil || err.Code != pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN || statErr == nil {
		t.Fatalf("open: %v; known_hosts: %v", err, statErr)
	}
}

// A nil answer is a cancel, not an empty password: the password is asked once, not tried empty three times.
func TestRespondNilIsCancel(t *testing.T) {
	st := serve(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}, Password: "pw"}, true)
	asked := 0
	st.a.Subscribe(func(e *pb.Event) {
		if q := e.GetPromptAsk(); q != nil {
			asked++
			if err := st.a.Respond(q.GetPromptId(), nil); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true}); err == nil {
		t.Fatal("logged in with a nil answer")
	}
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
}

// A key file TAZsh cannot use is the user's to fix, not the server refusing: its own codes, same text.
func TestSessionKeyFileErrors(t *testing.T) {
	encrypted := func(t *testing.T, dir string) string {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("right"))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "id_enc")
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// How the OS words reading a directory ("is a directory"; "Incorrect function." on Windows), with the path as %[1]s.
	dir := t.TempDir()
	_, readDir := os.ReadFile(dir) //nolint:gosec // test reads its own temp dir
	dirText := strings.ReplaceAll(readDir.Error(), dir, "%[1]s")
	for _, tt := range []struct {
		name string
		key  func(t *testing.T, st *sshTest) string
		code pb.ErrorCode
		text string // the end of the message, as the CLI has always printed it
	}{
		{"missing", func(t *testing.T, st *sshTest) string { return st.keyFile + ".gone" },
			pb.ErrorCode_ERROR_CODE_KEY_FILE_UNREADABLE, `identity "k": key file %s does not exist`},
		{"public key", func(t *testing.T, st *sshTest) string {
			pub := st.keyFile + ".pub"
			if err := os.WriteFile(pub, ssh.MarshalAuthorizedKey(sshxtest.NewSigner(t).PublicKey()), 0o600); err != nil {
				t.Fatal(err)
			}
			return pub
		}, pb.ErrorCode_ERROR_CODE_KEY_FILE_UNREADABLE, `identity "k": %s is not a private key TAZsh can read`},
		{"directory", func(t *testing.T, st *sshTest) string { return t.TempDir() },
			pb.ErrorCode_ERROR_CODE_KEY_FILE_UNREADABLE, `identity "k": read key file %s: ` + dirText},
		{"wrong passphrase", func(t *testing.T, st *sshTest) string { return encrypted(t, t.TempDir()) },
			pb.ErrorCode_ERROR_CODE_KEY_PASSPHRASE_WRONG, `identity "k": wrong passphrase for %s (3 attempts)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := serve(t, sshxtest.Options{}, true)
			path := tt.key(t, st)
			must(st.a.EditIdentity(ctx, &pb.EditIdentityRequest{IdentityRef: "k", Patch: &pb.IdentityPatch{KeyRef: ptr(path)}}))(t)
			asked := 0
			st.a.Subscribe(func(e *pb.Event) {
				if q := e.GetPromptAsk(); q != nil {
					asked++
					if err := st.a.Respond(q.GetPromptId(), &pb.PromptAnswer{Answer: []byte("wrong")}); err != nil {
						t.Error(err)
					}
				}
			})
			_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Interactive: true})
			if err == nil || err.Code != tt.code || !strings.HasSuffix(err.Message, ": "+fmt.Sprintf(tt.text, path)) ||
				!proto.Equal(err.KeyFile, &pb.KeyFile{Identity: "k", Path: path}) {
				t.Fatalf("open: %v (%v, %v)", err, err.Code, err.KeyFile)
			}
			if tt.code == pb.ErrorCode_ERROR_CODE_KEY_PASSPHRASE_WRONG && asked != 3 {
				t.Errorf("asked %d times", asked)
			}
		})
	}
}

// A listener may hold back a session's output (back-pressure, spec 008): the session stops reading
// from the server meanwhile, and closing it still ends it, because the listener stops waiting on SessionDone.
func TestPausedOutputStillCloses(t *testing.T) {
	st := serve(t, sshxtest.Options{}, true)
	paused := make(chan string, 1)
	t.Cleanup(st.a.Subscribe(func(e *pb.Event) {
		if d := e.GetSessionData(); d != nil {
			select {
			case paused <- d.GetSessionId():
			default:
			}
			<-st.a.SessionDone(d.GetSessionId())
		}
	}))
	id, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "yes"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-paused:
	case <-time.After(10 * time.Second):
		t.Fatal("no output")
	}
	must(st.a.CloseSession(ctx, &pb.SessionCloseRequest{SessionId: id}))(t)
	if e, _ := st.until(t, isClosed); e.GetSessionClosed().GetReason() != pb.CloseReason_CLOSE_REASON_CLOSED {
		t.Errorf("closed: %v", e)
	}
	select {
	case <-st.a.SessionDone(id):
	default:
		t.Error("SessionDone of an ended session is not closed")
	}
}

// open_ref comes back on the open's PromptAsk and Notice events, which arrive before the response:
// the front end uses it to tell which open asks (spec 008, audit run-5). A ref over 64 bytes is refused.
func TestOpenRefEchoed(t *testing.T) {
	st := serve(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}, Keyboard: "123456", Instruction: "Read this"}, true)
	var refs []string
	st.a.Subscribe(func(e *pb.Event) {
		if n := e.GetNotice(); n != nil {
			refs = append(refs, "notice:"+n.GetOpenRef())
		}
		if q := e.GetPromptAsk(); q != nil {
			refs = append(refs, "ask:"+q.GetOpenRef())
			if err := st.a.Respond(q.GetPromptId(), &pb.PromptAnswer{Answer: []byte("123456")}); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true, OpenRef: "o1"}); err != nil {
		t.Fatal(err)
	}
	st.until(t, isClosed)
	if want := []string{"notice:o1", "ask:o1"}; !slices.Equal(refs, want) {
		t.Errorf("refs %q, want %q", refs, want)
	}
	_, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", OpenRef: strings.Repeat("x", 65)})
	if code(t, err) != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("long ref: %v", err)
	}
}
