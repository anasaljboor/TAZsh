package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"

	"github.com/anasaljboor/tazsh/internal/tui"
)

// cmdUI runs the host browser full screen. It only reads the catalog.
func cmdUI(stdin io.Reader, stdout io.Writer) error {
	in, inOK := terminal(stdin)
	out, outOK := terminal(stdout)
	if !inOK || !outOK {
		return errors.New("tazsh ui needs a terminal: run it without redirecting stdin or stdout")
	}
	// ponytail: no Connector yet, Enter shows the `tazsh connect` command; spec 006 part 3 runs it.
	r := lipgloss.NewRenderer(out)
	// Ask the terminal for its background now, before bubbletea reads stdin: its answer would arrive as keys.
	r.HasDarkBackground()
	m, err := tui.New(view, nil, r)
	if err != nil {
		return err //nolint:wrapcheck // view's errors already say what failed
	}
	if _, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithInput(in), tea.WithOutput(out)).Run(); err != nil {
		return fmt.Errorf("ui: %w", err)
	}
	return nil
}

// terminal returns x as a file when it is a terminal.
func terminal(x any) (*os.File, bool) {
	f, ok := x.(*os.File)
	return f, ok && term.IsTerminal(int(f.Fd())) //nolint:gosec // a file descriptor fits in an int
}
