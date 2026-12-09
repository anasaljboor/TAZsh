package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"google.golang.org/protobuf/proto"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/gui/bind"
)

// echoApp answers every call with method name + request, and fails session.open with HOST_KEY_UNKNOWN.
type echoApp struct{}

func (echoApp) Call(_ context.Context, method string, req []byte) ([]byte, error) {
	if method == "session.open" {
		b, _ := proto.Marshal(&pb.Error{Code: pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN})
		return b, errors.New("unknown host key")
	}
	return append([]byte(method), req...), nil
}
func (echoApp) Subscribe(func(*pb.Event)) func()       { return func() {} }
func (echoApp) Respond(string, *pb.PromptAnswer) error { return nil }
func (echoApp) SessionDone(string) <-chan struct{}     { return make(chan struct{}) }

// The frontend's transport (frontend/src/wails.ts) and Wails' bindings agree: the method names it
// calls exist, []byte travels as base64, and a failure's cause is {"error": base64 pb.Error}.
func TestFrontendTransportMatchesBindings(t *testing.T) {
	ts, err := os.ReadFile("frontend/src/wails.ts")
	if err != nil {
		t.Fatal(err)
	}
	prefix := regexp.MustCompile(`const bridge = "([^"]+)"`).FindSubmatch(ts)
	if prefix == nil || !strings.Contains(string(ts), `"`+bind.Event+`"`) {
		t.Fatalf("wails.ts does not name the bridge type and the %q event", bind.Event)
	}
	b, closeB := bind.New(echoApp{}, func([]byte) {})
	defer closeB()
	application.New(application.Options{Name: "test"}) // Bindings log through the app; it is never run
	bs := application.NewBindings(nil, nil)
	if err := bs.Add(application.NewService(b)); err != nil {
		t.Fatal(err)
	}
	call := func(method string, args ...string) (any, error) {
		m := bs.Get(&application.CallOptions{MethodName: string(prefix[1]) + method})
		if m == nil {
			t.Fatalf("wails.ts calls %s%s, which is not bound", prefix[1], method)
		}
		raw := make([]json.RawMessage, len(args))
		for i, a := range args {
			raw[i] = json.RawMessage(a)
		}
		return m.Call(context.Background(), raw)
	}

	got, err := call("Call", `"catalog.get"`, `"AQI="`) // request bytes 01 02, base64 as the frontend sends them
	if err != nil || string(got.([]byte)) != "catalog.get\x01\x02" {
		t.Errorf("Call = %q, %v", got, err)
	}
	_, err = call("Call", `"session.open"`, `""`)
	wire, _ := json.Marshal(err) // what reaches the frontend
	var rejected struct {
		Cause struct{ Error []byte } `json:"cause"`
	}
	e := &pb.Error{}
	if jerr := json.Unmarshal(wire, &rejected); jerr != nil || proto.Unmarshal(rejected.Cause.Error, e) != nil ||
		e.GetCode() != pb.ErrorCode_ERROR_CODE_HOST_KEY_UNKNOWN {
		t.Errorf("failure reached the frontend as %s, want cause.error = encoded HOST_KEY_UNKNOWN", wire)
	}
	if _, err := call("Respond", `"p1"`, `""`); err != nil {
		t.Errorf("Respond: %v", err)
	}
	if _, err := call("Ack", `"s1"`, `5`); err != nil {
		t.Errorf("Ack: %v", err)
	}
}

// The app's menu keeps the edit keys and Quit, and drops what Wails' default macOS menu adds:
// Close Window on ⌘W (the session's key: it would end every session), Reload on ⌘R (the frontend
// would forget the sessions it opened) and Help → Learn More (it loads a remote site into the window).
func TestMenu(t *testing.T) {
	application.New(application.Options{Name: "test"}) // roles read the app's name; it is never run
	m := menu()
	for _, r := range []application.Role{application.Copy, application.Paste, application.SelectAll, application.Undo} {
		if m.FindByRole(r) == nil {
			t.Errorf("role %d missing", r)
		}
	}
	for _, r := range []application.Role{application.CloseWindow, application.Reload, application.ForceReload,
		application.OpenDevTools, application.HelpMenu, application.FileMenu, application.ViewMenu} {
		if m.FindByRole(r) != nil {
			t.Errorf("role %d present", r)
		}
	}
	if m.FindByLabel("Learn More") != nil {
		t.Error("Learn More present")
	}
}

// With HOME missing or empty the WebView loads nothing and the window stays blank, so main checks it
// first and says what is wrong in a native dialog (2026-12-09).
func TestHomeProblem(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ dir, want string }{
		{dir, ""},
		{"", "is not set"},
		{filepath.Join(dir, "gone"), "does not exist"},
		{file, "is not a folder"},
	} {
		got := ""
		if err := homeProblem(c.dir); err != nil {
			got = err.Error()
		}
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("homeProblem(%q) = %q, want %q", c.dir, got, c.want)
		}
	}
}
