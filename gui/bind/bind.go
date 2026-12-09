// Package bind is the desktop app's bridge to app/ (spec 008 part 3): calls, events, prompt answers and
// output flow control, as protobuf bytes. It converts and threads, nothing else (docs/ARCHITECTURE.md,
// "Adapters"). It does not import Wails: main wires it in, so it is tested without a window.
package bind

import (
	"context"
	"fmt"
	"sync"

	"google.golang.org/protobuf/proto"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// Event is the name of the Wails event that carries each pb.Event, encoded.
const Event = "tazsh:event"

// window is how much of one session's output may be sent to the frontend and not yet acknowledged
// (Ack). Beyond it, that session's output waits on the server: memory stays bounded however slow
// the frontend is, and nothing is dropped. Eight of app's 32 KiB batches.
const window = 256 << 10

// App is what the bridge uses of *app.App; tests use a fake.
type App interface {
	Call(ctx context.Context, method string, req []byte) ([]byte, error)
	Subscribe(fn func(*pb.Event)) (stop func())
	Respond(promptID string, answer *pb.PromptAnswer) error
	SessionDone(id string) <-chan struct{}
}

// Bridge is bound to one window. Its exported methods are what the frontend can call.
type Bridge struct {
	app    App
	emit   func(event []byte)
	unsub  func()
	closed chan struct{}

	mu    sync.Mutex
	shut  bool
	open  map[string]bool  // sessions this window opened, ended when it closes
	flows map[string]*flow // output in flight, per session
}

type flow struct {
	unacked int
	more    chan struct{} // signalled by Ack; one waiter: a session's events come one at a time
}

// New subscribes to a's events and sends each to emit, encoded. close ends the window's sessions,
// releases any held output and unsubscribes; it is not a method, so the frontend cannot call it.
func New(a App, emit func(event []byte)) (b *Bridge, close func()) {
	b = &Bridge{app: a, emit: emit, closed: make(chan struct{}), open: map[string]bool{}, flows: map[string]*flow{}}
	b.unsub = a.Subscribe(b.deliver)
	var once sync.Once
	return b, func() { once.Do(b.close) }
}

// Failure is a failed call. Wails sends it to the frontend as the rejection's cause,
// {"error": base64 of the pb.Error}: the frontend branches on its ErrorCode, never on text.
type Failure struct {
	Encoded []byte `json:"error"`
	message string
}

func (f *Failure) Error() string { return f.message }

func failure(e *pb.Error) *Failure {
	b, _ := proto.Marshal(e) // a pb.Error always encodes
	return &Failure{Encoded: b, message: e.GetMessage()}
}

// methods are the app/ methods the window uses; Call refuses the rest, so a script in the WebView,
// if one ever ran, could not edit the catalog or import (docs/NOTES.md, audit run-5).
var methods = map[string]bool{
	"catalog.get": true, "host.resolve": true,
	"session.open": true, "session.input": true, "session.resize": true, "session.close": true,
}

// Call runs an app/ method (app.Call): request and response are encoded protobuf messages.
func (b *Bridge) Call(ctx context.Context, method string, request []byte) ([]byte, error) {
	if !methods[method] {
		return nil, failure(&pb.Error{Code: pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: fmt.Sprintf("method %q: not available in the desktop app", method), Field: "method"})
	}
	resp, err := b.app.Call(ctx, method, request)
	if err != nil {
		if len(resp) == 0 {
			return nil, failure(&pb.Error{Code: pb.ErrorCode_ERROR_CODE_INTERNAL, Message: err.Error()})
		}
		return nil, &Failure{Encoded: resp, message: err.Error()}
	}
	if method == "session.open" {
		b.opened(resp)
	}
	return resp, nil
}

// opened remembers a session the window opened; one opened as the window closes is closed at once.
func (b *Bridge) opened(resp []byte) {
	r := &pb.SessionOpenResponse{}
	if proto.Unmarshal(resp, r) != nil {
		return
	}
	b.mu.Lock()
	shut := b.shut
	if !shut {
		b.open[r.GetSessionId()] = true
	}
	b.mu.Unlock()
	if shut {
		b.end(r.GetSessionId())
	}
}

// Respond answers a PromptAsk with an encoded pb.PromptAnswer. answer may hold a password: this copy
// is zeroed before Respond returns, as app zeroes its own.
func (b *Bridge) Respond(promptID string, answer []byte) error {
	defer clear(answer)
	a := &pb.PromptAnswer{}
	if err := decodeAnswer(answer, a); err != nil {
		return failure(&pb.Error{Code: pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: fmt.Sprintf("decode answer: %v", err), Field: "answer"})
	}
	if err := b.app.Respond(promptID, a); err != nil {
		if e, ok := err.(interface{ Proto() *pb.Error }); ok {
			return failure(e.Proto())
		}
		return failure(&pb.Error{Code: pb.ErrorCode_ERROR_CODE_INTERNAL, Message: err.Error()})
	}
	return nil
}

// decodeAnswer decodes into a; on an error it wipes what was decoded (it may be part of a password).
func decodeAnswer(b []byte, a *pb.PromptAnswer) error {
	err := proto.Unmarshal(b, a)
	if err != nil {
		clear(a.GetAnswer())
	}
	return err //nolint:wrapcheck // Respond wraps it in the pb.Error
}

// Ack says the frontend has written n bytes of the session's output (data, not the encoded event):
// that much more may be sent.
func (b *Bridge) Ack(sessionID string, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.flows[sessionID]
	if !ok || n <= 0 {
		return
	}
	f.unacked = max(0, f.unacked-n)
	select {
	case f.more <- struct{}{}:
	default:
	}
}

// deliver sends one event to the frontend. Output is held while its session has a full window in
// flight; app then stops reading that session from the server (see app.Subscribe).
func (b *Bridge) deliver(e *pb.Event) {
	if d := e.GetSessionData(); d != nil && !b.hold(d.GetSessionId(), len(d.GetData())) {
		return
	}
	if c := e.GetSessionClosed(); c != nil {
		b.mu.Lock()
		delete(b.open, c.GetSessionId())
		delete(b.flows, c.GetSessionId())
		b.mu.Unlock()
	}
	select {
	case <-b.closed:
		return // the window is gone
	default:
	}
	if msg, err := proto.Marshal(e); err == nil { // an event from app always encodes
		b.emit(msg)
	}
}

// hold waits until n more bytes of the session fit in its window, or the session is closing
// (it must be able to finish), and counts them. It reports false when the window has closed.
func (b *Bridge) hold(sid string, n int) bool {
	done := b.app.SessionDone(sid)
	for {
		b.mu.Lock()
		f, ok := b.flows[sid]
		if !ok {
			f = &flow{more: make(chan struct{}, 1)}
			b.flows[sid] = f
		}
		if f.unacked < window {
			f.unacked += n
			b.mu.Unlock()
			return true
		}
		b.mu.Unlock()
		select {
		case <-f.more:
		case <-done:
			b.mu.Lock()
			f.unacked += n
			b.mu.Unlock()
			return true
		case <-b.closed:
			return false
		}
	}
}

func (b *Bridge) close() {
	b.mu.Lock()
	b.shut = true
	ids := make([]string, 0, len(b.open))
	for id := range b.open {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	close(b.closed) // releases held output first, so the sessions can end
	b.unsub()
	for _, id := range ids {
		b.end(id)
	}
}

// end closes a session; one that has ended meanwhile is NOT_FOUND, which is fine.
func (b *Bridge) end(id string) {
	req, _ := proto.Marshal(&pb.SessionCloseRequest{SessionId: id}) // always encodes
	_, _ = b.app.Call(context.Background(), "session.close", req)
}
