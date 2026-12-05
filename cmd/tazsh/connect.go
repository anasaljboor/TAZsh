package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/anasaljboor/tazsh/app"
	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// exitStatus makes run exit with code, printing err first if there is one.
type exitStatus struct {
	code int
	err  error
}

func (e *exitStatus) Error() string {
	if e.err == nil {
		return fmt.Sprintf("exit status %d", e.code)
	}
	return e.err.Error()
}

func cmdConnect(a *app.App, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var remote []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, remote = args[:i], args[i+1:]
	}
	fs := newFlags("connect")
	dryRun := fs.Bool("dry-run", false, "")
	pty := fs.Bool("t", false, "")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || (*pty && len(remote) == 0) {
		return errUsage
	}
	in, _ := stdin.(*os.File)
	local := isTerminal(in)
	if *dryRun {
		plan, err := a.PlanSession(context.Background(), &pb.SessionPlanRequest{HostRef: pos[0], Interactive: local})
		if err != nil {
			return err
		}
		printPlan(stdout, plan)
		return nil
	}
	r, err := a.ResolveHost(context.Background(), &pb.ResolveHostRequest{HostRef: pos[0]})
	if err != nil {
		return err
	}
	fmt.Fprintln(stderr, connectLine(r.GetConfig(), colour(stderr)))

	// Output is written as it arrives, on the session's goroutine, so it keeps its order.
	ended := make(chan *pb.SessionClosed, 1)
	defer a.Subscribe(func(e *pb.Event) {
		if d := e.GetSessionData(); d != nil {
			w := stdout
			if d.GetStderr() {
				w = stderr
			}
			_, _ = w.Write(d.GetData())
		}
		if c := e.GetSessionClosed(); c != nil {
			ended <- c
		}
	})()

	// Like OpenSSH, a shell gets a remote terminal only when the local side is one:
	// piped input to a shell is then not echoed back with \r\n line endings.
	command := remoteCommand(remote)
	req := &pb.SessionOpenRequest{HostRef: r.GetConfig().GetHostId(), Command: command, Pty: *pty || (command == "" && local),
		Term: os.Getenv("TERM"), Interactive: local}
	if req.Pty && local {
		req.Size = terminalSize(in)
	}
	ctx, stop := signalContext()
	defer stop()
	open, err := a.OpenSession(ctx, req)
	if err != nil {
		if s := interrupted(ctx); s != nil {
			return s
		}
		return err
	}
	id := open.GetSessionId()
	if req.Pty && local {
		restore, err := rawMode(in)
		if err != nil {
			return err
		}
		defer restore() // also runs while a panic unwinds this goroutine
		defer watchResize(in, restore, func(z *pb.TerminalSize) {
			_, _ = a.ResizeSession(context.Background(), &pb.SessionResizeRequest{SessionId: id, Size: z})
		})()
	}
	// shortcut: this read stays blocked on a terminal after the session ends (and eats one keystroke);
	// fine for `tazsh connect`, which exits next.
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := stdin.Read(buf)
			eof := err != nil
			if _, ierr := a.SessionInput(context.Background(), &pb.SessionInputRequest{SessionId: id, Data: buf[:n], Eof: eof}); ierr != nil || eof {
				return
			}
		}
	}()

	select {
	case <-ctx.Done():
		return interrupted(ctx)
	case c := <-ended:
		return sessionEnd(c)
	}
}

// sessionEnd turns how a session ended into connect's exit status (spec 005b).
func sessionEnd(c *pb.SessionClosed) error {
	if c.GetExitCode() == 0 && c.GetError() == nil {
		return nil
	}
	var err error
	if c.GetError() != nil {
		err = errors.New(c.GetError().GetMessage())
	}
	return &exitStatus{code: int(c.GetExitCode()), err: err}
}

// signalCause is the signal that cancelled the connect context.
type signalCause struct{ sig syscall.Signal }

func (s signalCause) Error() string { return "interrupted (" + sigNames[s.sig] + ")" }

var sigNames = map[syscall.Signal]string{syscall.SIGINT: "SIGINT", syscall.SIGTERM: "SIGTERM", syscall.SIGHUP: "SIGHUP"}

// signalContext is cancelled by SIGINT, SIGTERM or SIGHUP, with the signal as its cause
// (signal.NotifyContext's cause is only text).
func signalContext() (context.Context, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	ctx, cancel := context.WithCancelCause(context.Background())
	go func() {
		select {
		case s := <-ch:
			cancel(signalCause{s.(syscall.Signal)}) //nolint:forcetypeassert // Notify only delivers the syscall signals above
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(ch); cancel(nil) }
}

// interrupted is the exit status for a signal that stopped the connect, like a shell's 128+N; nil if none did.
func interrupted(ctx context.Context) *exitStatus {
	var s signalCause
	if !errors.As(context.Cause(ctx), &s) {
		return nil
	}
	return &exitStatus{code: 128 + int(s.sig), err: s}
}

// remoteCommand sends one argument as written (so "ls | wc -l" works) and
// quotes each of several, so "sh -c 'exit 3'" reaches the remote shell intact.
func remoteCommand(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9@%_+=:,./-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// connectLine is "connecting to acme / prod / db-1 (PROD) via acme / bastion".
func connectLine(cfg *pb.EffectiveConfig, colour bool) string {
	line := "connecting to " + cfg.GetPath()
	switch env := cfg.GetEnv(); {
	case env == pb.Env_ENV_PROD && colour:
		line += " (\x1b[31mPROD\x1b[0m)"
	case env == pb.Env_ENV_PROD:
		line += " (PROD)"
	case env != pb.Env_ENV_UNSPECIFIED:
		line += " (" + envName(env) + ")"
	}
	if len(cfg.GetJumpChain()) > 0 {
		var via []string
		for _, j := range cfg.GetJumpChain() {
			via = append(via, j.GetPath())
		}
		line += " via " + strings.Join(via, " > ")
	}
	return line
}

// colour is true when w is a terminal and NO_COLOR is not set (https://no-color.org).
func colour(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && os.Getenv("NO_COLOR") == "" && term.IsTerminal(int(f.Fd())) //nolint:gosec // a file descriptor fits in an int
}

// printPlan shows the chain and the auth each hop would try, touching no network and no key file.
func printPlan(w io.Writer, plan *pb.SessionPlan) {
	chain := []string{"you"}
	for _, h := range plan.GetHops() {
		c := h.GetConfig()
		chain = append(chain, fmt.Sprintf("%s (%s@%s:%d)", c.GetPath(), c.GetUser(), c.GetAddress(), c.GetPort()))
	}
	fmt.Fprintln(w, strings.Join(chain, " → "))
	for _, h := range plan.GetHops() {
		var auth []string
		for _, step := range h.GetAuth() {
			switch step.GetKind() {
			case pb.AuthKind_AUTH_KIND_AGENT:
				auth = append(auth, "ssh-agent")
			case pb.AuthKind_AUTH_KIND_KEY:
				auth = append(auth, fmt.Sprintf("key %s (identity %s)", step.GetIdentity().GetKeyRef(), step.GetIdentity().GetName()))
			case pb.AuthKind_AUTH_KIND_KEYBOARD_INTERACTIVE:
				auth = append(auth, "keyboard-interactive")
			case pb.AuthKind_AUTH_KIND_PASSWORD:
				auth = append(auth, "password")
			}
		}
		if len(auth) == 0 {
			auth = []string{"nothing: no agent, no identity, no terminal to ask for a password"}
		}
		fmt.Fprintf(w, "  %s: %s\n", h.GetConfig().GetPath(), strings.Join(auth, ", then "))
	}
}

// envName is how an env reads in connect's line: "dev", "staging".
func envName(e pb.Env) string {
	for name, v := range envs {
		if v == e {
			return name
		}
	}
	return e.String()
}
