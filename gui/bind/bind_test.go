package bind

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// fakeApp records what the bridge asks of app/ and lets a test send events.
type fakeApp struct {
	mu       sync.Mutex
	fn       func(*pb.Event)
	unsubbed bool
	closes   []string // session.close calls
	done     map[string]chan struct{}
	answer   *pb.PromptAnswer
	call     func(method string, req []byte) ([]byte, error)
}

func newFake() *fakeApp { return &fakeApp{done: map[string]chan struct{}{}} }

func (f *fakeApp) Call(_ context.Context, method string, req []byte) ([]byte, error) {
	if method == "session.close" {
		r := &pb.SessionCloseRequest{}
		_ = proto.Unmarshal(req, r)
		f.mu.Lock()
		f.closes = append(f.closes, r.GetSessionId())
		f.mu.Unlock()
		return nil, nil
	}
	return f.call(method, req)
}

func (f *fakeApp) Subscribe(fn func(*pb.Event)) func() {
	f.fn = fn
	return func() { f.mu.Lock(); f.unsubbed = true; f.mu.Unlock() }
}

func (f *fakeApp) Respond(_ string, a *pb.PromptAnswer) error {
	f.answer = a
	if a.GetCancel() {
		return codeErr{pb.ErrorCode_ERROR_CODE_NOT_FOUND}
	}
	return nil
}

func (f *fakeApp) SessionDone(id string) <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done[id] == nil {
		f.done[id] = make(chan struct{})
	}
	return f.done[id]
}

// codeErr stands in for *app.Error.
type codeErr struct{ code pb.ErrorCode }

func (e codeErr) Error() string    { return e.code.String() }
func (e codeErr) Proto() *pb.Error { return &pb.Error{Code: e.code, Message: e.Error()} }
func data(sid string, b []byte) *pb.Event {
	return &pb.Event{Event: &pb.Event_SessionData{SessionData: &pb.SessionData{SessionId: sid, Data: b}}}
}

// frontend collects emitted events, decoded.
type frontend struct{ ch chan *pb.Event }

func newFrontend() *frontend { return &frontend{ch: make(chan *pb.Event, 1024)} }

func (fe *frontend) emit(b []byte) {
	e := &pb.Event{}
	if err := proto.Unmarshal(b, e); err != nil {
		panic(err)
	}
	fe.ch <- e
}

func (fe *frontend) next(t *testing.T) *pb.Event {
	t.Helper()
	select {
	case e := <-fe.ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
		return nil
	}
}

// wireCause is the rejection's cause as Wails' default error marshaller sends it.
func wireCause(t *testing.T, err error) *pb.Error {
	t.Helper()
	j, jerr := json.Marshal(&err)
	if jerr != nil {
		t.Fatal(jerr)
	}
	var cause struct{ Error []byte }
	if jerr := json.Unmarshal(j, &cause); jerr != nil {
		t.Fatal(jerr)
	}
	e := &pb.Error{}
	if uerr := proto.Unmarshal(cause.Error, e); uerr != nil {
		t.Fatal(uerr)
	}
	return e
}

func TestCallRoundTrip(t *testing.T) {
	f := newFake()
	f.call = func(method string, req []byte) ([]byte, error) { return append([]byte(method+":"), req...), nil }
	b, closeB := New(f, newFrontend().emit)
	defer closeB()
	got, err := b.Call(context.Background(), "catalog.get", []byte{1, 2})
	if err != nil || string(got) != "catalog.get:\x01\x02" {
		t.Errorf("Call = %q, %v", got, err)
	}
}

func TestCallErrorKeepsCode(t *testing.T) {
	f := newFake()
	enc, _ := proto.Marshal(&pb.Error{Code: pb.ErrorCode_ERROR_CODE_HOST_KEY_MISMATCH, Message: "mismatch"})
	f.call = func(method string, _ []byte) ([]byte, error) {
		if method == "catalog.get" {
			return nil, errors.New("encode failed")
		}
		return enc, errors.New("mismatch")
	}
	b, closeB := New(f, newFrontend().emit)
	defer closeB()
	_, err := b.Call(context.Background(), "session.open", nil)
	if e := wireCause(t, err); e.GetCode() != pb.ErrorCode_ERROR_CODE_HOST_KEY_MISMATCH {
		t.Errorf("code %v, want HOST_KEY_MISMATCH", e.GetCode())
	}
	_, err = b.Call(context.Background(), "catalog.get", nil)
	if e := wireCause(t, err); e.GetCode() != pb.ErrorCode_ERROR_CODE_INTERNAL {
		t.Errorf("no encoded error: code %v, want INTERNAL", e.GetCode())
	}
}

func TestEventsInOrder(t *testing.T) {
	f, fe := newFake(), newFrontend()
	_, closeB := New(f, fe.emit)
	defer closeB()
	sent := []*pb.Event{
		{Event: &pb.Event_Notice{Notice: &pb.Notice{SessionId: "s1", Message: "banner"}}},
		data("s1", []byte("one")), data("s1", []byte("two")),
		{Event: &pb.Event_SessionClosed{SessionClosed: &pb.SessionClosed{SessionId: "s1", ExitCode: 3}}},
	}
	for _, e := range sent {
		f.fn(e)
	}
	for i, want := range sent {
		if got := fe.next(t); !proto.Equal(got, want) {
			t.Errorf("event %d = %v, want %v", i, got, want)
		}
	}
}

// A slow frontend: every byte arrives, in order, and no more than a window is ever in flight.
func TestBackPressureKeepsEveryByte(t *testing.T) {
	f, fe := newFake(), newFrontend()
	b, closeB := New(f, fe.emit)
	defer closeB()
	const batch, batches = 32 << 10, 64 // 2 MiB, as app batches it
	var want bytes.Buffer
	go func() { // app's session goroutine: one event at a time
		for i := range batches {
			chunk := bytes.Repeat([]byte{byte(i)}, batch)
			f.fn(data("s1", chunk))
		}
	}()
	for i := range batches {
		want.Write(bytes.Repeat([]byte{byte(i)}, batch))
	}

	time.Sleep(100 * time.Millisecond) // nothing acknowledged yet: the session must be held at one window
	if n := len(fe.ch); n > window/batch {
		t.Fatalf("%d batches sent without an ack, want at most %d", n, window/batch)
	}
	var got bytes.Buffer
	for got.Len() < want.Len() {
		d := fe.next(t).GetSessionData().GetData()
		b.mu.Lock()
		inFlight := b.flows["s1"].unacked
		b.mu.Unlock()
		if inFlight > window+batch {
			t.Fatalf("%d bytes in flight, bound is %d", inFlight, window+batch)
		}
		got.Write(d)
		time.Sleep(time.Millisecond) // the frontend writing to the terminal
		b.Ack("s1", len(d))
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Errorf("output differs: %d bytes, want %d", got.Len(), want.Len())
	}
}

// Held output does not keep a closing session alive: app closes SessionDone, the bridge lets it through.
func TestHeldOutputReleasedWhenSessionCloses(t *testing.T) {
	f, fe := newFake(), newFrontend()
	_, closeB := New(f, fe.emit)
	defer closeB()
	finished := make(chan struct{})
	go func() {
		for range 2 * window / 1024 {
			f.fn(data("s1", make([]byte, 1024)))
		}
		close(finished)
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-finished:
		t.Fatal("output was not held")
	default:
	}
	f.mu.Lock()
	close(f.done["s1"]) // app closes it when the session starts closing
	f.mu.Unlock()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("still held after the session started closing")
	}
}

func TestRespondZeroesItsCopy(t *testing.T) {
	f := newFake()
	b, closeB := New(f, newFrontend().emit)
	defer closeB()
	answer, _ := proto.Marshal(&pb.PromptAnswer{Answer: []byte("hunter2")})
	if err := b.Respond("p1", answer); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(answer, make([]byte, len(answer))) {
		t.Errorf("answer bytes not zeroed: %q", answer)
	}
	if string(f.answer.GetAnswer()) != "hunter2" {
		t.Errorf("app got %q", f.answer.GetAnswer())
	}

	cancel, _ := proto.Marshal(&pb.PromptAnswer{Cancel: true}) // the fake fails it as app does an unknown prompt
	if e := wireCause(t, b.Respond("gone", cancel)); e.GetCode() != pb.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("code %v, want NOT_FOUND", e.GetCode())
	}
	bad := []byte{0xff, 0xff, 0xff}
	if e := wireCause(t, b.Respond("p2", bad)); e.GetCode() != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Errorf("code %v, want INVALID_ARGUMENT", e.GetCode())
	}
	if !bytes.Equal(bad, []byte{0, 0, 0}) {
		t.Errorf("undecodable answer not zeroed: %v", bad)
	}
}

func TestWindowCloseEndsItsSessions(t *testing.T) {
	f, fe := newFake(), newFrontend()
	f.call = func(_ string, req []byte) ([]byte, error) {
		r := &pb.SessionOpenRequest{}
		_ = proto.Unmarshal(req, r)
		return proto.Marshal(&pb.SessionOpenResponse{SessionId: r.GetHostRef()}) // session named after its host
	}
	b, closeB := New(f, fe.emit)
	for _, host := range []string{"s7", "s8"} {
		req, _ := proto.Marshal(&pb.SessionOpenRequest{HostRef: host})
		if _, err := b.Call(context.Background(), "session.open", req); err != nil {
			t.Fatal(err)
		}
	}
	f.fn(&pb.Event{Event: &pb.Event_SessionClosed{SessionClosed: &pb.SessionClosed{SessionId: "s8"}}}) // ended by itself
	fe.next(t)
	held := make(chan struct{})
	go func() { // s7 has a full window in flight: closing must release it
		for range window/1024 + 1 {
			f.fn(data("s7", make([]byte, 1024)))
		}
		close(held)
	}()
	time.Sleep(50 * time.Millisecond)

	closeB()
	closeB() // twice is fine
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("held output not released by close")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.closes) != 1 || f.closes[0] != "s7" || !f.unsubbed {
		t.Errorf("closed %v, unsubscribed %v; want [s7], true", f.closes, f.unsubbed)
	}

	// A session whose open completes after the window closed is closed at once.
	req, _ := proto.Marshal(&pb.SessionOpenRequest{HostRef: "s9"})
	f.mu.Unlock()
	_, _ = b.Call(context.Background(), "session.open", req)
	f.mu.Lock()
	if f.closes[len(f.closes)-1] != "s9" {
		t.Errorf("late session not closed: %v", f.closes)
	}
}

// The frontend may call only the methods the window uses: a script in the WebView, if one ever ran,
// could not edit the catalog or import (audit run-5, hardening 1). The refused call never reaches app.
func TestCallAllowlist(t *testing.T) {
	f := newFake()
	var called []string
	f.call = func(method string, _ []byte) ([]byte, error) { called = append(called, method); return nil, nil }
	b, closeB := New(f, newFrontend().emit)
	defer closeB()
	for _, m := range []string{"catalog.get", "host.resolve", "session.input", "session.resize"} {
		if _, err := b.Call(context.Background(), m, nil); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
	for _, m := range []string{"catalog.import", "host.add", "host.edit", "host.remove", "identity.add", "session.plan", ""} {
		_, err := b.Call(context.Background(), m, nil)
		if e := wireCause(t, err); e.GetCode() != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || e.GetField() != "method" {
			t.Errorf("%q: %v, want INVALID_ARGUMENT on method", m, e)
		}
	}
	if want := []string{"catalog.get", "host.resolve", "session.input", "session.resize"}; !slices.Equal(called, want) {
		t.Errorf("app saw %q, want %q", called, want)
	}
}

// An answer that fails to decode part-way may already hold a decoded password: it is wiped (hardening 2).
func TestUndecodableAnswerWiped(t *testing.T) {
	good, _ := proto.Marshal(&pb.PromptAnswer{Answer: []byte("hunter2")})
	a := &pb.PromptAnswer{}
	if decodeAnswer(append(good, 0xff), a) == nil { // a truncated tag after the answer field
		t.Fatal("no error")
	}
	if !bytes.Equal(a.GetAnswer(), make([]byte, len(a.GetAnswer()))) {
		t.Errorf("partly decoded answer kept: %q", a.GetAnswer())
	}
}
