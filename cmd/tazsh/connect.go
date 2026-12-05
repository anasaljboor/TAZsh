package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/sshx"
	"github.com/anasaljboor/tazsh/internal/store"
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

func cmdConnect(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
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
	c, d, err := view()
	if err != nil {
		return err
	}
	id, err := core.LookupHost(c, pos[0])
	if err != nil {
		return err //nolint:wrapcheck // already names the host
	}
	cfg, err := core.Resolve(c, id, d)
	if err != nil {
		return err //nolint:wrapcheck // already names the host
	}
	name := func(hostID string) string { return core.HostPath(c, hostID) }

	in, _ := stdin.(*os.File)
	prompter := termPrompter{in: in, out: stderr}
	agentSock := os.Getenv("SSH_AUTH_SOCK")
	if *dryRun {
		printPlan(stdout, cfg, name, agentSock, prompter.Interactive())
		return nil
	}
	fmt.Fprintln(stderr, connectLine(cfg, name, colour(stderr)))

	dbPath, err := store.DefaultPath()
	if err != nil {
		return fmt.Errorf("find known_hosts: %w", err)
	}
	userKnown := ""
	if h, err := os.UserHomeDir(); err == nil {
		userKnown = filepath.Join(h, ".ssh", "known_hosts") // read only: TAZsh never writes to ~/.ssh
	}
	ctx, stop := signalContext()
	defer stop()
	cl, err := sshx.Dial(ctx, cfg, sshx.Options{
		HostKeys:    &sshx.HostKeys{UserFile: userKnown, OwnFile: filepath.Join(filepath.Dir(dbPath), "known_hosts"), Prompter: prompter},
		Prompter:    prompter,
		AgentSocket: agentSock,
		Name:        name,
	})
	if err != nil {
		if s := interrupted(ctx); s != nil {
			return s
		}
		return fmt.Errorf("connect %s: %w", name(id), err)
	}
	defer func() { _ = cl.Close() }()
	// Like OpenSSH, a shell gets a remote terminal only when the local side is one:
	// piped input to a shell is then not echoed back with \r\n line endings.
	command, local := remoteCommand(remote), isTerminal(in)
	sio := sshx.IO{Stdin: stdin, Stdout: stdout, Stderr: stderr, TermType: os.Getenv("TERM")}
	usePTY := *pty || (command == "" && local)
	if usePTY && local {
		sio.Size = terminalSize(in)
		restore, err := rawMode(in)
		if err != nil {
			return err
		}
		defer restore() // also runs while a panic unwinds this goroutine
		var stopResize func()
		sio.Resize, stopResize = watchResize(in, restore)
		defer stopResize()
	}
	// shortcut: the stdin copy stays blocked on a terminal read after the session ends (and eats one keystroke);
	// fine for `tazsh connect`, which exits next.
	code, err := cl.Run(ctx, command, usePTY, sio)
	switch {
	case code == 0 && err == nil:
		return nil
	case interrupted(ctx) != nil:
		return interrupted(ctx)
	case errors.Is(err, sshx.ErrConnectionLost):
		err = fmt.Errorf("connection to %s lost", name(id))
	}
	return &exitStatus{code: code, err: err}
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
func connectLine(cfg core.EffectiveConfig, name func(string) string, colour bool) string {
	line := "connecting to " + name(cfg.HostID)
	switch {
	case cfg.Env == "prod" && colour:
		line += " (\x1b[31mPROD\x1b[0m)"
	case cfg.Env == "prod":
		line += " (PROD)"
	case cfg.Env != "":
		line += " (" + string(cfg.Env) + ")"
	}
	if len(cfg.JumpChain) > 0 {
		var via []string
		for _, j := range cfg.JumpChain {
			via = append(via, name(j.HostID))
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
func printPlan(w io.Writer, cfg core.EffectiveConfig, name func(string) string, agentSock string, interactive bool) {
	hops := append(slices.Clone(cfg.JumpChain), cfg)
	chain := []string{"you"}
	for _, h := range hops {
		chain = append(chain, fmt.Sprintf("%s (%s@%s:%s)", name(h.HostID), h.User, h.Address, strconv.Itoa(h.Port)))
	}
	fmt.Fprintln(w, strings.Join(chain, " → "))
	for _, h := range hops {
		var auth []string
		if agentSock != "" {
			auth = append(auth, "ssh-agent")
		}
		if h.Identity != nil {
			auth = append(auth, fmt.Sprintf("key %s (identity %s)", h.Identity.KeyRef, h.Identity.Name))
		}
		if interactive {
			auth = append(auth, "keyboard-interactive", "password")
		}
		if len(auth) == 0 {
			auth = []string{"nothing: no agent, no identity, no terminal to ask for a password"}
		}
		fmt.Fprintf(w, "  %s: %s\n", name(h.HostID), strings.Join(auth, ", then "))
	}
}

// view reads the catalog for connect; no database yet means an empty catalog.
// ponytail: connect still reads the store and core itself; spec 007 part 4 moves it onto the app's session API.
func view() (*core.Catalog, core.Defaults, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, core.Defaults{}, fmt.Errorf("find database: %w", err)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
		return c, defaults(core.Defaults{}), nil
	}
	s, err := store.Open(path)
	if err != nil {
		return nil, core.Defaults{}, fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = s.Close() }()
	c, d, _, err := s.Load(context.Background())
	if err != nil {
		return nil, core.Defaults{}, fmt.Errorf("read database: %w", err)
	}
	return c, defaults(d), nil
}

// defaults fills in the current OS user and port 22 unless defaults were stored.
func defaults(d core.Defaults) core.Defaults {
	if d != (core.Defaults{}) {
		return d
	}
	return core.Defaults{User: osUser(), Port: 22}
}
