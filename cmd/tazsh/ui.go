package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/tui"
)

// cmdUI runs the host browser full screen. It only reads the catalog.
func cmdUI(a *app.App, stdin io.Reader, stdout, stderr io.Writer) error {
	in, inOK := terminal(stdin)
	out, outOK := terminal(stdout)
	if !inOK || !outOK {
		return errors.New("tazsh ui needs a terminal: run it without redirecting stdin or stdout")
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("ui: find the tazsh binary: %w", err)
	}
	load := func() (*pb.GetCatalogResponse, error) {
		return a.GetCatalog(context.Background(), &pb.GetCatalogRequest{})
	}
	m, err := tui.New(load, execConnector{exe: exe, stderr: stderr})
	if err != nil {
		return err //nolint:wrapcheck // the app's errors already say what failed
	}
	if _, err := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out)).Run(); err != nil {
		return fmt.Errorf("ui: %w", err)
	}
	return nil
}

// terminal returns x as a file when it is a terminal.
func terminal(x any) (*os.File, bool) {
	f, ok := x.(*os.File)
	return f, ok && term.IsTerminal(int(f.Fd())) //nolint:gosec // a file descriptor fits in an int
}

// execConnector runs `tazsh connect HOSTID` as a child process while the TUI
// gives up the terminal, so a session from the TUI is exactly a `tazsh connect`:
// prompts, host-key checks, raw mode, terminal restore and exit codes.
type execConnector struct {
	exe    string    // this binary
	stderr io.Writer // where the child's stderr goes, besides errLine
}

func (e execConnector) Connect(hostID string) tea.Cmd {
	errs := &errLine{}
	cmd := exec.Command(e.exe, "connect", hostID) // #nosec G204 -- this binary, and a host ID from the catalog
	cmd.Stderr = io.MultiWriter(e.stderr, errs)
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return sessionEnded(hostID, err, errs.last()) })
}

// sessionEnded turns how the child ended into the TUI's message.
func sessionEnded(hostID string, err error, line string) tui.SessionEnded {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return tui.SessionEnded{HostID: hostID}
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return tui.SessionEnded{HostID: hostID, Code: exit.ExitCode(), Err: line}
	}
	return tui.SessionEnded{HostID: hostID, Code: -1, Err: "tazsh connect: " + err.Error()}
}

const maxErrLine = 1024

// errLine keeps the last line that starts with "tazsh: ", without that prefix: the
// error `tazsh connect` printed, for the status bar. Lines are cut at maxErrLine bytes.
// It is read after the child exits, when exec has finished copying, so it needs no lock.
type errLine struct {
	cur  []byte // the line being written
	line string
}

func (l *errLine) Write(p []byte) (int, error) {
	for _, b := range p {
		if b == '\n' {
			l.end()
		} else if len(l.cur) < maxErrLine {
			l.cur = append(l.cur, b)
		}
	}
	return len(p), nil
}

func (l *errLine) end() {
	if s, ok := strings.CutPrefix(strings.TrimRight(string(l.cur), "\r"), "tazsh: "); ok {
		l.line = s
	}
	l.cur = l.cur[:0]
}

func (l *errLine) last() string {
	l.end()
	return l.line
}
