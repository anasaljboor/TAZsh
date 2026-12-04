package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

const defaultTerm = "xterm-256color"

// IO is what a session reads and writes.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Term is the local terminal (usually os.Stdin): it is put in raw mode for
	// a remote terminal and restored on every exit path. nil or not a terminal: no raw mode.
	Term     *os.File
	TermType string // TERM for the remote terminal; "" = xterm-256color
}

// Run starts a login shell (command "") or runs command, and returns the
// remote exit status. A remote terminal is requested when pty is set, or for
// a shell when the local side is a terminal: like OpenSSH, piped input to a
// shell gets no terminal, so it is not echoed back with \r\n line endings.
// A command killed by a signal returns 255 and an error saying so;
// a lost connection returns 255 and ErrConnectionLost.
func (c *Client) Run(ctx context.Context, command string, pty bool, sio IO) (int, error) {
	s, err := c.NewSession()
	if err != nil {
		return 1, fmt.Errorf("open session: %w", err)
	}
	defer func() { _ = s.Close() }()
	s.Stdout, s.Stderr = sio.Stdout, sio.Stderr

	var fd int
	local := sio.Term != nil && term.IsTerminal(int(sio.Term.Fd())) //nolint:gosec // a file descriptor fits in an int
	if local {
		fd = int(sio.Term.Fd()) //nolint:gosec // a file descriptor fits in an int
	}
	if pty || (command == "" && local) {
		w, h := 80, 24
		if local {
			if cw, ch, err := term.GetSize(fd); err == nil {
				w, h = cw, ch
			}
		}
		tt := sio.TermType
		if tt == "" {
			tt = defaultTerm
		}
		if err := s.RequestPty(tt, h, w, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
			return 1, fmt.Errorf("request terminal: %w", err)
		}
		if local {
			restore, err := rawMode(fd)
			if err != nil {
				return 1, err
			}
			defer restore() // also runs while a panic unwinds this goroutine
			stop := watchResize(fd, s, restore)
			defer stop()
		}
	}

	// Stdin is copied by our own goroutine: x/crypto's Wait would wait for stdin to reach EOF,
	// which a terminal never does.
	// shortcut: the copy stays blocked on a terminal read after Run returns (and eats one keystroke);
	// fine for `tazsh connect`, which exits next. The TUI needs a cancellable reader (poll on the fd).
	if sio.Stdin != nil {
		in, err := s.StdinPipe()
		if err != nil {
			return 1, fmt.Errorf("session stdin: %w", err)
		}
		go func() {
			_, _ = io.Copy(in, sio.Stdin)
			_ = in.Close()
		}()
	}

	if command == "" {
		err = s.Shell()
	} else {
		err = s.Start(command)
	}
	if err != nil {
		return 1, fmt.Errorf("start: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	return c.exitStatus(ctx, s.Wait())
}

// ErrConnectionLost means the session ended with no exit status: the target or a jump host went away.
var ErrConnectionLost = errors.New("connection lost")

func (c *Client) exitStatus(ctx context.Context, err error) (int, error) {
	var exit *ssh.ExitError
	var missing *ssh.ExitMissingError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit) && exit.Signal() != "":
		return 255, fmt.Errorf("remote command killed by signal %s", exit.Signal())
	case errors.As(err, &exit):
		return exit.ExitStatus(), nil
	case c.Err() != nil:
		return 255, fmt.Errorf("%w: %w", ErrConnectionLost, c.Err())
	case ctx.Err() != nil:
		return 1, fmt.Errorf("session: %w", ctx.Err())
	case errors.As(err, &missing):
		return 255, ErrConnectionLost
	}
	return 1, fmt.Errorf("session: %w", err)
}

// rawMode puts the terminal in raw mode and returns a restore that is safe to call more than once.
func rawMode(fd int) (func(), error) {
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("raw mode: %w", err)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = term.Restore(fd, old) }) }, nil
}

// guard restores the terminal before a panic in a session goroutine kills the process.
func guard(restore func()) {
	if r := recover(); r != nil {
		restore()
		panic(r)
	}
}
