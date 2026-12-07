package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/creack/pty"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

func TestTermPrompterNotATerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	p := termPrompter{in: f, out: &bytes.Buffer{}}
	if _, err := p.Prompt(&pb.PromptAsk{Message: "q? "}); !errors.Is(err, errNotInteractive) || p.Interactive() {
		t.Errorf("err = %v", err)
	}
}

func TestTermPrompterOnTerminal(t *testing.T) {
	needPTY(t)
	screen, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = screen.Close(); _ = tty.Close() }()
	var shown bytes.Buffer
	p := termPrompter{in: tty, out: &shown}
	if !p.Interactive() {
		t.Fatal("a pty is not interactive")
	}
	for _, tt := range []struct {
		secret bool
		typed  string
		want   string
	}{
		{false, "yes\nnext", "yes"}, // "next" stays unread for the session
		{true, "hunter2\n", "hunter2"},
	} {
		if _, err := screen.Write([]byte(tt.typed)); err != nil {
			t.Fatal(err)
		}
		got, err := p.Prompt(&pb.PromptAsk{Message: "Q? ", Secret: tt.secret})
		if err != nil || string(got.GetAnswer()) != tt.want {
			t.Errorf("secret=%v: got %q, err %v", tt.secret, got, err)
		}
		if !tt.secret {
			// Drop "next" and the echo before the secret round.
			_, _ = screen.Write([]byte("\n"))
			_, _ = p.Prompt(&pb.PromptAsk{})
		}
	}
	// A host key: "yes" confirms the fingerprint shown, anything else nothing.
	hk := &pb.PromptAsk{Kind: pb.PromptKind_PROMPT_KIND_HOST_KEY, HostKey: &pb.HostKey{Fingerprint: "SHA256:abc"}}
	for typed, want := range map[string]string{"yes\n": "SHA256:abc", "y\n": "", "SHA256:abc\n": ""} {
		if _, err := screen.Write([]byte(typed)); err != nil {
			t.Fatal(err)
		}
		got, err := p.Prompt(hk)
		if err != nil || got.GetConfirmFingerprint() != want || got.GetAnswer() != nil {
			t.Errorf("host key, typed %q: got %v, err %v", typed, got, err)
		}
	}
	if !strings.HasPrefix(shown.String(), "Q? ") {
		t.Errorf("prompt shown: %q", shown.String())
	}
}
