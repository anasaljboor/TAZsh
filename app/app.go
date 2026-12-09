// Package app is the one API every TAZsh front end uses (docs/ARCHITECTURE.md, "The app API").
//
// In-process front ends (CLI, TUI) call the typed methods; bridges use Call with
// encoded protobuf messages, which behaves the same. Every error is an *Error.
// No front-end concerns live here: no flags, no printing, no colours, no terminals.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"runtime"
	"strings"
	"sync"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/store"
)

// Paths says where the app keeps its files; each platform has its own.
type Paths interface {
	Database() (string, error) // the catalog database file
	Home() (string, error)     // the user's home, to check key paths that start with "~/"
}

// OSPaths keeps the database in $TAZSH_HOME, or tazsh/ in the user config directory.
type OSPaths struct{}

// Database is $TAZSH_HOME/tazsh.db, or tazsh/tazsh.db in the user config directory.
func (OSPaths) Database() (string, error) { return store.DefaultPath() } //nolint:wrapcheck // names what failed

// Home is the user's home directory.
func (OSPaths) Home() (string, error) { return os.UserHomeDir() } //nolint:wrapcheck // names what failed

// AgentSocket is $SSH_AUTH_SOCK, or on Windows when it is unset the OpenSSH agent's named pipe
// (the agent may not be running: a dead agent is skipped when connecting).
func (OSPaths) AgentSocket() string {
	if p := os.Getenv("SSH_AUTH_SOCK"); p != "" || runtime.GOOS != "windows" {
		return p
	}
	return `\\.\pipe\openssh-ssh-agent`
}

// User is the login name the defaults fall back to.
func (OSPaths) User() string {
	if u, err := user.Current(); err == nil {
		return loginName(u.Username)
	}
	return os.Getenv("USER")
}

// loginName drops the DOMAIN\ that Windows account names carry: the server knows the name only.
func loginName(account string) string {
	_, name, found := strings.Cut(account, `\`)
	if !found {
		return account
	}
	return name
}

// Options are the platform services an App runs on.
type Options struct {
	Paths       Paths  // required
	DefaultUser string // login name when nothing sets one and no defaults are stored
	AgentSocket string // the ssh-agent socket; "" = no agent
	// Prompter asks in-process; nil: questions are PromptAsk events, answered with Respond.
	Prompter Prompter
	// shortcut: no Clock yet; add one when something needs testable time.
}

// App is the TAZsh core behind one API. Its methods are safe for concurrent use.
type App struct {
	opt       Options
	mu        sync.Mutex // guards everything below
	st        *store.Store
	closed    bool
	next      int // the last ID handed out to a session, prompt or listener
	sessions  map[string]*session
	prompts   map[string]pending
	listeners map[int]func(*pb.Event)
	wg        sync.WaitGroup // session goroutines
}

// New returns an App. It opens nothing yet: the database is opened on first use,
// and created only by the first change.
func New(opt Options) (*App, error) {
	if opt.Paths == nil {
		return nil, invalid("paths", "app: Options.Paths is required")
	}
	return &App{opt: opt, sessions: map[string]*session{}, prompts: map[string]pending{},
		listeners: map[int]func(*pb.Event){}}, nil
}

// Close ends every session (each sends its SessionClosed), waits for them, and closes
// the database. Calls after Close fail with UNAVAILABLE.
func (a *App) Close() error {
	a.mu.Lock()
	a.closed = true
	for _, s := range a.sessions {
		s.closing = true
		s.cancel()
	}
	a.mu.Unlock()
	a.wg.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st == nil {
		return nil
	}
	err := a.st.Close()
	a.st = nil
	if err != nil {
		return errorf(pb.ErrorCode_ERROR_CODE_INTERNAL, "close database: %v", err)
	}
	return nil
}

// db opens the database once. Without create and with no database yet, it returns nil:
// reading an empty catalog creates nothing.
func (a *App) db(create bool) (*store.Store, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.closed:
		return nil, errorf(pb.ErrorCode_ERROR_CODE_UNAVAILABLE, "app is closed")
	case a.st != nil:
		return a.st, nil
	}
	path, err := a.opt.Paths.Database()
	if err != nil {
		return nil, errorf(pb.ErrorCode_ERROR_CODE_INTERNAL, "find database: %v", err)
	}
	if _, err := os.Stat(path); !create && errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	st, err := store.Open(path)
	if err != nil {
		code := pb.ErrorCode_ERROR_CODE_INTERNAL
		if errors.Is(err, store.ErrNewerSchema) {
			code = pb.ErrorCode_ERROR_CODE_NEWER_SCHEMA
		}
		return nil, errorf(code, "open database: %v", err)
	}
	a.st = st
	return st, nil
}

// snapshot is the catalog as loaded, with what saving it needs.
type snapshot struct {
	st  *store.Store // nil: no database yet
	c   *core.Catalog
	d   core.Defaults
	rev store.Revision
}

func (a *App) load(ctx context.Context, create bool) (snapshot, error) {
	st, err := a.db(create)
	if err != nil {
		return snapshot{}, err
	}
	if st == nil {
		c := &core.Catalog{Hosts: map[string]core.Host{}, Groups: map[string]core.Group{}, Identities: map[string]core.Identity{}}
		return snapshot{c: c, d: a.defaults(core.Defaults{})}, nil
	}
	c, d, rev, err := st.Load(ctx)
	if err != nil {
		return snapshot{}, errorf(pb.ErrorCode_ERROR_CODE_INTERNAL, "read database: %v", err)
	}
	return snapshot{st, c, a.defaults(d), rev}, nil
}

// defaults are the stored ones, or the platform's user and port 22 when none were stored.
func (a *App) defaults(d core.Defaults) core.Defaults {
	if d != (core.Defaults{}) {
		return d
	}
	return core.Defaults{User: a.opt.DefaultUser, Port: 22}
}

// change loads the catalog, lets edit change it and saves it. It fails with CONFLICT
// if the catalog was saved since base (when given) or while edit ran.
func (a *App) change(ctx context.Context, base *int64, edit func(c *core.Catalog) (*pb.ChangeResponse, error)) (*pb.ChangeResponse, error) {
	s, err := a.load(ctx, true)
	if err != nil {
		return nil, err
	}
	if base != nil && store.Revision(*base) != s.rev {
		return nil, errorf(pb.ErrorCode_ERROR_CODE_CONFLICT, "catalog changed since revision %d (now %d)", *base, s.rev)
	}
	resp, err := edit(s.c)
	if err != nil {
		return nil, err
	}
	rev, err := s.st.Save(ctx, s.c, s.d, s.rev)
	if err != nil {
		return nil, saveError("save: ", err)
	}
	resp.Revision = int64(rev)
	return resp, nil
}

func saveError(prefix string, err error) *Error {
	code := pb.ErrorCode_ERROR_CODE_INTERNAL
	switch {
	case errors.Is(err, store.ErrConflict):
		code = pb.ErrorCode_ERROR_CODE_CONFLICT
	case errors.Is(err, store.ErrInvalid):
		code = pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
	}
	return &Error{Code: code, Message: fmt.Sprintf("%s%v", prefix, err)}
}
