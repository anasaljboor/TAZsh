package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/sshx"
)

// Output is sent as SessionData every batchDelay, or sooner once batchSize bytes are waiting.
const (
	batchDelay = 5 * time.Millisecond
	batchSize  = 32 << 10
	maxOpenRef = 64 // SessionOpenRequest.open_ref: a front end's id, not text
)

// Prompter asks the user in-process, instead of PromptAsk events (the CLI asks on its terminal).
// Its answers follow PromptAnswer's rules: a host key is trusted only through confirm_fingerprint.
// The app zeroes the answer bytes when done.
type Prompter interface {
	Interactive() bool
	Prompt(q *pb.PromptAsk) (*pb.PromptAnswer, error)
	Notice(msg string)
}

// errPromptCancelled is the answer of a user who declined to answer.
var errPromptCancelled = errors.New("cancelled")

type session struct {
	cancel  context.CancelFunc
	done    <-chan struct{} // closed once the session is closing or ending
	closing bool            // session.close or App.Close: the end is CLOSE_REASON_CLOSED; guarded by App.mu
	stdin   *io.PipeWriter
	resize  chan sshx.Size
}

// Subscribe calls fn with every event until stop is called. Events of one session come in order,
// on that session's goroutine. It may call Respond and the session methods, but never App.Close:
// Close waits for the session whose goroutine is running fn.
//
// fn must not block for long, with one exception: blocking on a SessionData event holds back that
// session's output (back-pressure). The session stops reading from the server, so its output waits
// there and in the SSH window, not in memory here. Such a wait must also end when SessionDone(id) is
// closed: the session cannot finish closing while its output is held.
func (a *App) Subscribe(fn func(*pb.Event)) (stop func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.next++
	id := a.next
	a.listeners[id] = fn
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.listeners, id)
	}
}

func (a *App) emit(e *pb.Event) {
	a.mu.Lock()
	fns := make([]func(*pb.Event), 0, len(a.listeners))
	for _, fn := range a.listeners {
		fns = append(fns, fn)
	}
	a.mu.Unlock()
	for _, fn := range fns {
		fn(e)
	}
}

// SessionDone is closed once session id is closing (session.close, App.Close) or has ended; for an
// unknown id it is closed already. A listener holding back the session's output stops waiting then.
func (a *App) SessionDone(id string) <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.sessions[id]; ok {
		return s.done
	}
	done := make(chan struct{})
	close(done)
	return done
}

// Respond answers the PromptAsk with promptID. An answer to a prompt that is gone
// (answered, or its session ended) is NOT_FOUND; confirm_fingerprint on a prompt other than
// a host key's is INVALID_ARGUMENT, and the prompt still waits. Either way the bytes are zeroed.
func (a *App) Respond(promptID string, answer *pb.PromptAnswer) error {
	a.mu.Lock()
	p, ok := a.prompts[promptID]
	misplaced := ok && p.kind != pb.PromptKind_PROMPT_KIND_HOST_KEY && answer.GetConfirmFingerprint() != ""
	if ok && !misplaced {
		delete(a.prompts, promptID)
		// Sent under a.mu, so a session ending now drains and wipes it (never blocks: buffered, one sender).
		p.ch <- answer
	}
	a.mu.Unlock()
	switch {
	case !ok:
		clear(answer.GetAnswer()) // a password typed too late is still a password
		return &Error{Code: pb.ErrorCode_ERROR_CODE_NOT_FOUND, Message: fmt.Sprintf("prompt %q: not found", promptID), Field: "prompt_id"}
	case misplaced:
		clear(answer.GetAnswer())
		return invalid("confirm_fingerprint", "prompt %q: confirm_fingerprint is only for host-key prompts", promptID)
	}
	return nil
}

// OpenSession connects to a host through its jump chain and starts a shell or command (session.open).
// It returns once connected; questions on the way are PromptAsk events, or go to Options.Prompter.
// Output and the end arrive as SessionData and SessionClosed events.
func (a *App) OpenSession(ctx context.Context, req *pb.SessionOpenRequest) (*pb.SessionOpenResponse, error) {
	if len(req.GetOpenRef()) > maxOpenRef {
		return nil, invalid("open_ref", "open_ref: longer than %d bytes", maxOpenRef)
	}
	s, err := a.load(ctx, false)
	if err != nil {
		return nil, err
	}
	cfg, err := resolve(s, req.GetHostRef())
	if err != nil {
		return nil, err
	}
	hk, err := a.hostKeys()
	if err != nil {
		return nil, err
	}

	sctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	ss := &session{cancel: cancel, done: sctx.Done(), stdin: pw, resize: make(chan sshx.Size, 1)}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		cancel()
		return nil, errorf(pb.ErrorCode_ERROR_CODE_UNAVAILABLE, "app is closed")
	}
	a.next++
	id := "s" + strconv.Itoa(a.next)
	a.sessions[id] = ss
	a.wg.Add(1)
	a.mu.Unlock()
	// end forgets the session. It runs before SessionClosed goes out, so a front end
	// acting on that event never finds the session still there.
	end := func() bool {
		cancel()
		_ = pr.Close() // ends sshx's stdin copy
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.sessions, id)
		return ss.closing
	}

	var fp Prompter = &eventPrompter{a: a, ctx: sctx, sid: id, ref: req.GetOpenRef(), interactive: req.GetInteractive()}
	if a.opt.Prompter != nil {
		fp = a.opt.Prompter
	}
	p := sshxPrompter{fp, id}
	hk.Prompter = p
	name := func(hostID string) string { return core.HostPath(s.c, hostID) }
	stop := context.AfterFunc(ctx, cancel) // the caller giving up stops the dial, not the session
	cl, err := sshx.Dial(sctx, cfg, sshx.Options{HostKeys: hk, Prompter: p, AgentSocket: a.opt.AgentSocket, Name: name})
	stop()
	if err != nil {
		end()
		a.wg.Done()
		return nil, connectError(name(cfg.HostID), err)
	}

	out := &batcher{a: a, sid: id}
	sio := sshx.IO{Stdin: pr, Stdout: out.stream(false), Stderr: out.stream(true), TermType: req.GetTerm(),
		Size: sshx.Size{Cols: int(req.GetSize().GetCols()), Rows: int(req.GetSize().GetRows())}, Resize: ss.resize}
	go func() {
		defer a.wg.Done() // after the event: App.Close returns once every SessionClosed is out
		code, err := cl.Run(sctx, req.GetCommand(), req.GetPty(), sio)
		_ = pr.Close() // input from here on fails at once, even from a listener of the last output
		_ = cl.Close()
		out.flush()
		closing := end()
		a.emit(&pb.Event{Event: &pb.Event_SessionClosed{SessionClosed: closed(id, name(cfg.HostID), code, err, closing)}})
	}()
	return &pb.SessionOpenResponse{SessionId: id}, nil
}

// hostKeys checks against the user's known_hosts (read only) and TAZsh's own, next to the database.
func (a *App) hostKeys() (*sshx.HostKeys, error) {
	db, err := a.opt.Paths.Database()
	if err != nil {
		return nil, errorf(pb.ErrorCode_ERROR_CODE_INTERNAL, "find known_hosts: %v", err)
	}
	hk := &sshx.HostKeys{OwnFile: filepath.Join(filepath.Dir(db), "known_hosts")}
	if home, err := a.opt.Paths.Home(); err == nil {
		hk.UserFile = filepath.Join(home, ".ssh", "known_hosts") // TAZsh never writes to ~/.ssh
	}
	return hk, nil
}

// connectError is a failed connect with the code a front end acts on; the message is the CLI's.
func connectError(name string, err error) *Error {
	e := errorf(pb.ErrorCode_ERROR_CODE_UNAVAILABLE, "connect %s: %s", name, cleanRemote(err.Error(), true, maxMultiLine))
	var mm *sshx.HostKeyMismatchError
	var auth *sshx.AuthError
	var kf *sshx.KeyFileError
	switch {
	case errors.As(err, &mm):
		e.Code = pb.ErrorCode_ERROR_CODE_HOST_KEY_MISMATCH
		e.Message = fmt.Sprintf("connect %s: %v", name, err) // TAZsh's own text and known_hosts lines, never cut
		e.Mismatch = &pb.HostKeyMismatch{Host: mm.Host, Type: mm.Type, Fingerprint: mm.Fingerprint}
		for _, k := range mm.Known {
			e.Mismatch.Known = append(e.Mismatch.Known, &pb.KnownKey{File: k.File, Line: i32(k.Line), Type: k.Type, Fingerprint: k.Fingerprint})
		}
	case errors.Is(err, sshx.ErrHostKeyUnknown):
		e.Code = pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN
	case errors.As(err, &kf):
		e.Code, e.KeyFile = pb.ErrorCode_ERROR_CODE_KEY_FILE_UNREADABLE, &pb.KeyFile{Identity: kf.Identity, Path: kf.Path}
		if kf.WrongPassphrase {
			e.Code = pb.ErrorCode_ERROR_CODE_KEY_PASSPHRASE_WRONG
		}
	case errors.As(err, &auth):
		e.Code, e.Tried = pb.ErrorCode_ERROR_CODE_AUTH_FAILED, auth.Tried
	}
	return e
}

// closed is how a session ended, in the exit codes of spec 005b.
func closed(id, name string, code int, err error, closing bool) *pb.SessionClosed {
	c := &pb.SessionClosed{SessionId: id, ExitCode: i32(code)}
	var sig *sshx.SignalError
	switch {
	case closing:
		c.Reason = pb.CloseReason_CLOSE_REASON_CLOSED
	case err == nil:
		c.Reason = pb.CloseReason_CLOSE_REASON_EXITED
	case errors.As(err, &sig):
		c.Reason, c.Signal = pb.CloseReason_CLOSE_REASON_SIGNALED, cleanRemote(sig.Signal, false, maxSignal)
		c.Error = errorf(pb.ErrorCode_ERROR_CODE_UNAVAILABLE, "%v", &sshx.SignalError{Signal: c.Signal}).Proto()
	case errors.Is(err, sshx.ErrConnectionLost):
		c.Reason = pb.CloseReason_CLOSE_REASON_CONNECTION_LOST
		c.Error = errorf(pb.ErrorCode_ERROR_CODE_CONNECTION_LOST, "connection to %s lost", name).Proto()
	default:
		c.Reason = pb.CloseReason_CLOSE_REASON_FAILED // e.g. the server refused the session, in its own words
		c.Error = errorf(pb.ErrorCode_ERROR_CODE_UNAVAILABLE, "%s", cleanRemote(err.Error(), true, maxMultiLine)).Proto()
	}
	return c
}

func (a *App) session(id string) (*session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[id]
	if !ok {
		return nil, &Error{Code: pb.ErrorCode_ERROR_CODE_NOT_FOUND, Message: fmt.Sprintf("session %q: not found", id), Field: "session_id"}
	}
	return s, nil
}

// SessionInput sends bytes to the session's stdin, and with eof ends it (session.input).
func (a *App) SessionInput(_ context.Context, req *pb.SessionInputRequest) (*pb.SessionInputResponse, error) {
	s, err := a.session(req.GetSessionId())
	if err != nil {
		return nil, err
	}
	if _, err := s.stdin.Write(req.GetData()); err != nil {
		return nil, errorf(pb.ErrorCode_ERROR_CODE_UNAVAILABLE, "session %q has ended", req.GetSessionId())
	}
	if req.GetEof() {
		_ = s.stdin.Close()
	}
	return &pb.SessionInputResponse{}, nil
}

// ResizeSession changes the remote terminal's size; only the latest size waiting is kept (session.resize).
func (a *App) ResizeSession(_ context.Context, req *pb.SessionResizeRequest) (*pb.SessionResizeResponse, error) {
	s, err := a.session(req.GetSessionId())
	if err != nil {
		return nil, err
	}
	z := sshx.Size{Cols: int(req.GetSize().GetCols()), Rows: int(req.GetSize().GetRows())}
	for {
		select {
		case s.resize <- z:
			return &pb.SessionResizeResponse{}, nil
		default:
			select {
			case <-s.resize: // drop the older size nobody read yet
			default:
			}
		}
	}
}

// CloseSession ends a session; SessionClosed with CLOSE_REASON_CLOSED follows (session.close).
func (a *App) CloseSession(_ context.Context, req *pb.SessionCloseRequest) (*pb.SessionCloseResponse, error) {
	a.mu.Lock()
	s, ok := a.sessions[req.GetSessionId()]
	if ok {
		s.closing = true
	}
	a.mu.Unlock()
	if !ok {
		return nil, &Error{Code: pb.ErrorCode_ERROR_CODE_NOT_FOUND, Message: fmt.Sprintf("session %q: not found", req.GetSessionId()), Field: "session_id"}
	}
	s.cancel()
	return &pb.SessionCloseResponse{}, nil
}

// batcher turns session output into SessionData events, in order, a batch at a time.
type batcher struct {
	a      *App
	sid    string
	mu     sync.Mutex
	buf    []byte
	stderr bool
	timer  *time.Timer
}

type stream struct {
	b      *batcher
	stderr bool
}

func (b *batcher) stream(stderr bool) io.Writer { return stream{b, stderr} }

func (s stream) Write(p []byte) (int, error) {
	b := s.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.buf) > 0 && b.stderr != s.stderr {
		b.flushLocked() // one event holds one stream
	}
	b.stderr = s.stderr
	b.buf = append(b.buf, p...)
	switch {
	case len(b.buf) >= batchSize:
		b.flushLocked()
	case b.timer == nil:
		b.timer = time.AfterFunc(batchDelay, b.flush)
	}
	return len(p), nil
}

func (b *batcher) flush() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.flushLocked()
}

// flushLocked sends what is waiting. It emits under b.mu, so batches never overtake each other.
func (b *batcher) flushLocked() {
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if len(b.buf) == 0 {
		return
	}
	data := b.buf
	b.buf = nil
	b.a.emit(&pb.Event{Event: &pb.Event_SessionData{SessionData: &pb.SessionData{SessionId: b.sid, Data: data, Stderr: b.stderr}}})
}

// eventPrompter asks with PromptAsk events and waits for Respond.
type eventPrompter struct {
	a           *App
	ctx         context.Context // the session's: closing it stops the wait
	sid         string
	ref         string // SessionOpenRequest.open_ref, echoed on every event
	interactive bool
}

// pending is a PromptAsk waiting for Respond.
type pending struct {
	kind pb.PromptKind
	ch   chan *pb.PromptAnswer // buffered: Respond never blocks
}

func (p *eventPrompter) Interactive() bool { return p.interactive }

func (p *eventPrompter) Notice(msg string) {
	p.a.emit(&pb.Event{Event: &pb.Event_Notice{Notice: &pb.Notice{SessionId: p.sid, Message: msg, OpenRef: p.ref}}})
}

func (p *eventPrompter) Prompt(q *pb.PromptAsk) (*pb.PromptAnswer, error) {
	if !p.interactive {
		return nil, sshx.ErrNotInteractive
	}
	q.PromptId, q.OpenRef = newPromptID(), p.ref
	ch := make(chan *pb.PromptAnswer, 1)
	p.a.mu.Lock()
	p.a.prompts[q.PromptId] = pending{q.GetKind(), ch}
	p.a.mu.Unlock()
	p.a.emit(&pb.Event{Event: &pb.Event_PromptAsk{PromptAsk: q}})
	select {
	case ans := <-ch:
		return ans, nil
	case <-p.ctx.Done():
		p.a.mu.Lock()
		delete(p.a.prompts, q.PromptId)
		p.a.mu.Unlock()
		select {
		case ans := <-ch: // answered just as the session ended
			clear(ans.GetAnswer())
		default:
		}
		return nil, fmt.Errorf("prompt: %w", p.ctx.Err())
	}
}

// newPromptID is 128 random bits in hex: only whoever received a PromptAsk can answer it.
func newPromptID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails: crypto/rand crashes the program instead
	return hex.EncodeToString(b)
}

// sshxPrompter puts sshx's questions to a Prompter (in-process, or events) as PromptAsk
// messages, and holds every answer to PromptAnswer's rules.
type sshxPrompter struct {
	p   Prompter
	sid string
}

func (p sshxPrompter) Interactive() bool { return p.p.Interactive() }
func (p sshxPrompter) Notice(msg string) { p.p.Notice(cleanRemote(msg, true, maxMultiLine)) }

func (p sshxPrompter) Prompt(q sshx.Question) ([]byte, error) {
	ans, err := p.answer(ask(q, p.sid))
	return ans.GetAnswer(), err // the caller clears it
}

// ConfirmHostKey trusts only a confirm_fingerprint equal to the fingerprint asked about; answer bytes are ignored.
func (p sshxPrompter) ConfirmHostKey(q sshx.Question) (bool, error) {
	a := ask(q, p.sid)
	fp := a.GetHostKey().GetFingerprint() // before the front end holds a: it may change the message
	ans, err := p.answer(a)
	if err != nil {
		return false, err
	}
	clear(ans.GetAnswer())
	return fp != "" && subtle.ConstantTimeCompare([]byte(ans.GetConfirmFingerprint()), []byte(fp)) == 1, nil
}

// answer asks a; a cancelled or nil answer is errPromptCancelled, and on any error the answer is wiped.
func (p sshxPrompter) answer(a *pb.PromptAsk) (*pb.PromptAnswer, error) {
	ans, err := p.p.Prompt(a)
	if err == nil && (ans == nil || ans.GetCancel()) { // nil is not an empty password
		err = errPromptCancelled
	}
	if err != nil {
		clear(ans.GetAnswer())
		return nil, err //nolint:wrapcheck // the front end's error is passed through as is
	}
	return ans, nil
}

var promptKinds = map[sshx.PromptKind]pb.PromptKind{
	sshx.PromptHostKey:             pb.PromptKind_PROMPT_KIND_HOST_KEY,
	sshx.PromptPassphrase:          pb.PromptKind_PROMPT_KIND_PASSPHRASE,
	sshx.PromptPassword:            pb.PromptKind_PROMPT_KIND_PASSWORD,
	sshx.PromptKeyboardInteractive: pb.PromptKind_PROMPT_KIND_KEYBOARD_INTERACTIVE,
}

func ask(q sshx.Question, sid string) *pb.PromptAsk {
	a := &pb.PromptAsk{SessionId: sid, Kind: promptKinds[q.Kind], Message: q.Message, Secret: q.Secret}
	if q.Kind == sshx.PromptKeyboardInteractive { // the server's question; the other kinds are TAZsh's text
		a.Message = cleanRemote(q.Message, false, maxLine)
	}
	if k := q.HostKey; k != nil {
		a.HostKey = &pb.HostKey{Host: k.Host, Type: k.Type, Fingerprint: k.Fingerprint}
	}
	return a
}
