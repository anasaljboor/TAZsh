package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

const defaultTerm = "xterm-256color"

// Size is a terminal size in characters.
type Size struct{ Cols, Rows int }

// IO is what a session reads and writes. Raw mode and the local terminal are
// the front end's business: sshx only sees bytes, a size and resizes.
type IO struct {
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	TermType string      // TERM for the remote terminal; "" = xterm-256color
	Size     Size        // of the remote terminal; zero = 80x24
	Resize   <-chan Size // new sizes for the remote terminal; nil = none
}

// Run starts a login shell (command "") or runs command, and returns the remote
// exit status. With pty, a remote terminal is requested.
// A command killed by a signal returns 255 and an error saying so;
// a lost connection returns 255 and ErrConnectionLost.
func (c *Client) Run(ctx context.Context, command string, pty bool, sio IO) (int, error) {
	s, err := c.NewSession()
	if err != nil {
		return 1, fmt.Errorf("open session: %w", err)
	}
	defer func() { _ = s.Close() }()
	s.Stdout, s.Stderr = sio.Stdout, sio.Stderr

	if pty {
		size := sio.Size
		if size.Cols <= 0 || size.Rows <= 0 {
			size = Size{80, 24}
		}
		tt := sio.TermType
		if tt == "" {
			tt = defaultTerm
		}
		if err := s.RequestPty(tt, size.Rows, size.Cols, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
			return 1, fmt.Errorf("request terminal: %w", err)
		}
		if sio.Resize != nil {
			done := make(chan struct{})
			defer close(done)
			go func() {
				for {
					select {
					case <-done:
						return
					case z := <-sio.Resize:
						_ = s.WindowChange(z.Rows, z.Cols)
					}
				}
			}()
		}
	}

	// Stdin is copied by our own goroutine: x/crypto's Wait would wait for stdin to reach EOF,
	// which a terminal never does. The copy ends when Stdin does.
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

// SignalError means the remote command was killed by a signal, e.g. "KILL".
type SignalError struct{ Signal string }

func (e *SignalError) Error() string { return "remote command killed by signal " + e.Signal }

// ErrConnectionLost means the session ended with no exit status: the target or a jump host went away.
var ErrConnectionLost = errors.New("connection lost")

func (c *Client) exitStatus(ctx context.Context, err error) (int, error) {
	var exit *ssh.ExitError
	var missing *ssh.ExitMissingError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit) && exit.Signal() != "":
		return 255, &SignalError{Signal: exit.Signal()}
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
