package main

import (
	"io"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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

	m, err := tui.New(view, nil, lipgloss.NewRenderer(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	for _, k := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("/")}, {Type: tea.KeyRunes, Runes: []rune("db-1")}} {
		next, _ = next.Update(k)
	}
	screen := next.View()
	for _, line := range show {
		if !strings.Contains(screen, strings.TrimSpace(line)) {
			t.Errorf("details lack the host show line %q:\n%s", line, screen)
		}
	}
}
