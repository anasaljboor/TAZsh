package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/tui"
)

func TestUINeedsTerminal(t *testing.T) {
	home(t)
	if errOut := fails(t, 1, "ui"); !strings.Contains(errOut, "tazsh ui needs a terminal") {
		t.Errorf("stderr %q", errOut)
	}
	fails(t, 2, "ui", "extra")
}

// The TUI's details pane shows the same lines as `tazsh host show`.
func TestUIDetailsMatchHostShow(t *testing.T) {
	home(t)
	ok(t, "identity", "add", "k", "--key", "/fake/keys/k", "--user", "deploy")
	ok(t, "host", "add", "bastion", "--address", "10.0.0.1")
	ok(t, "group", "add", "acme", "--env", "prod", "--identity", "k")
	ok(t, "group", "add", "prod", "--parent", "acme", "--port", "2222", "--jump", "bastion")
	ok(t, "host", "add", "db-1", "--address", "10.0.0.5", "--group", "acme/prod", "--tag", "db", "--tag", "eu")
	show := strings.Split(strings.TrimSpace(ok(t, "host", "show", "db-1")), "\n")[1:] // after the header

	a, err := app.New(app.Options{Paths: app.OSPaths{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	m, err := tui.New(func() (*pb.GetCatalogResponse, error) {
		return a.GetCatalog(context.Background(), &pb.GetCatalogRequest{})
	}, execConnector{})
	if err != nil {
		t.Fatal(err)
	}
	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	next, _ = next.Update(tea.KeyPressMsg{Text: "/db-1"}) // search for it, which selects it
	screen := next.View().Content
	for _, line := range show {
		if !strings.Contains(screen, strings.TrimSpace(line)) {
			t.Errorf("details lack the host show line %q:\n%s", line, screen)
		}
	}
}

func TestErrLine(t *testing.T) {
	for _, tt := range []struct {
		writes []string
		want   string
	}{
		{[]string{"connecting to db-1\n", "tazsh: connection to db-1 lost\n"}, "connection to db-1 lost"},
		// Split writes, CRLF, and the lines after a multi-line error keep the first line.
		{[]string{"tazsh: connect db-1: HOST KEY", " MISMATCH ...\r\n", "  known_hosts:1  ssh-ed25519 SHA256:x\n"}, "connect db-1: HOST KEY MISMATCH ..."},
		{[]string{"tazsh: no newline at the end"}, "no newline at the end"},
		{[]string{"connecting to db-1\n"}, ""},
		{[]string{"tazsh: " + strings.Repeat("x", 3*maxErrLine) + "\n"}, strings.Repeat("x", maxErrLine-len("tazsh: "))},
	} {
		var l errLine
		for _, w := range tt.writes {
			if n, err := l.Write([]byte(w)); n != len(w) || err != nil {
				t.Fatalf("Write = %d, %v", n, err)
			}
		}
		if got := l.last(); got != tt.want {
			t.Errorf("writes %q: last = %q, want %q", tt.writes, got, tt.want)
		}
	}
}

func TestSessionEnded(t *testing.T) {
	exit3 := exec.Command("sh", "-c", "exit 3").Run()
	for _, tt := range []struct {
		err  error
		line string
		want tui.SessionEnded
	}{
		{nil, "", tui.SessionEnded{HostID: "h"}},
		{exit3, "", tui.SessionEnded{HostID: "h", Code: 3}},
		{exit3, "auth failed", tui.SessionEnded{HostID: "h", Code: 3, Err: "auth failed"}},
		{errors.New("fork/exec /gone: no such file"), "", tui.SessionEnded{HostID: "h", Code: -1, Err: "tazsh connect: fork/exec /gone: no such file"}},
	} {
		if got := sessionEnded("h", tt.err, tt.line); got != tt.want {
			t.Errorf("sessionEnded(%v, %q) = %+v, want %+v", tt.err, tt.line, got, tt.want)
		}
	}
}
