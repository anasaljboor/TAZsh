package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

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

	m, err := tui.New(view, nil)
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
