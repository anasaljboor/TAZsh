package sshx

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/anasaljboor/tazsh/internal/core"
)

const maxSecretTries = 3

// Auth logs in to one hop with that hop's resolved user and identity, trying in order:
// the ssh-agent, the identity's key file, then keyboard-interactive and password.
type Auth struct {
	User        string
	Host        string         // shown in prompts, e.g. "db-1"
	Identity    *core.Identity // nil: no key file
	AgentSocket string         // SSH_AUTH_SOCK; "" = no agent
	Prompter    Prompter       // nil or not interactive: no passphrase or password prompts
	Timeout     time.Duration  // for the ssh-agent's replies; 0 = 10s
}

const defaultAgentTimeout = 10 * time.Second

// Methods returns the AuthCallback for one handshake, and done, which closes
// the agent connection and clears key material. Call done after the handshake.
func (a Auth) Methods() (ssh.ClientAuthCallback, func()) {
	st := &authState{a: a}
	stages := []func() ssh.AuthMethod{st.agentMethod, st.keyFileMethod, st.keyboardMethod, st.passwordMethod}
	next := 0
	var tried []string
	cb := func(ctx *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
		for next < len(stages) {
			i := next
			next++
			if !slices.Contains(ctx.AllowedMethods, methodName(i)) {
				continue
			}
			if m := stages[i](); m != nil {
				tried = append(tried, st.label(i))
				return m, nil
			}
		}
		if st.err != nil { // the key file's own error says more than the summary
			return nil, st.err
		}
		// Never nil, nil: x/crypto would then return the last method's error, which for a
		// keyboard-interactive the server fails at once is "unexpected message type 51".
		return nil, &AuthError{User: a.User, Tried: tried}
	}
	return cb, st.done
}

// AuthError means the server refused every method there was to try. Tried names
// the methods (key paths, never key material), in order.
type AuthError struct {
	User  string
	Tried []string
}

func (e *AuthError) Error() string {
	tried := strings.Join(e.Tried, ", ")
	if tried == "" {
		tried = "nothing the server accepts"
	}
	return fmt.Sprintf("authentication failed for %s (tried: %s)", e.User, tried)
}

// KeyFileError means the identity's key file could not be used: missing, unreadable or not a
// private key, or (WrongPassphrase) the passphrase was wrong every time. Its text names the
// identity and path, never key material or the passphrase.
type KeyFileError struct {
	Identity        string
	Path            string
	WrongPassphrase bool
	Err             error // what Error says
}

func (e *KeyFileError) Error() string { return e.Err.Error() }
func (e *KeyFileError) Unwrap() error { return e.Err }

// methodName is the SSH method of stage i, as servers list them.
func methodName(i int) string {
	return []string{"publickey", "publickey", "keyboard-interactive", "password"}[i]
}

// label names stage i for the "tried" list: never key material, only the path the user configured.
func (st *authState) label(i int) string {
	if i == 1 {
		return fmt.Sprintf("key %s (identity %s)", st.a.Identity.KeyRef, st.a.Identity.Name)
	}
	return []string{"ssh-agent", "", "keyboard-interactive", "password"}[i]
}

type authState struct {
	a         Auth
	agentConn net.Conn
	key       any   // parsed private key, cleared by done where the type allows it
	err       error // why the key file could not be used
}

func (st *authState) done() {
	if st.agentConn != nil {
		_ = st.agentConn.Close()
	}
	if k, ok := st.key.(*ed25519.PrivateKey); ok {
		clear(*k)
	}
	st.key = nil
}

func (st *authState) interactive() bool { return st.a.Prompter != nil && st.a.Prompter.Interactive() }

// agentMethod offers the agent's keys. When the identity's public key is known it offers only that
// key (like OpenSSH's IdentitiesOnly): other agent keys would use up the server's MaxAuthTries
// before the key file is tried.
func (st *authState) agentMethod() ssh.AuthMethod {
	if st.a.AgentSocket == "" {
		return nil
	}
	timeout := st.a.Timeout
	if timeout <= 0 {
		timeout = defaultAgentTimeout
	}
	conn, err := net.DialTimeout("unix", st.a.AgentSocket, timeout)
	if err != nil {
		return nil // like OpenSSH: a dead agent socket is skipped
	}
	// Closing the hop's TCP connection does not end a read on this socket: without a
	// deadline a stalled agent hangs the handshake past the timeout and Ctrl-C.
	_ = conn.SetDeadline(time.Now().Add(timeout))
	st.agentConn = conn
	return ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		signers, err := agent.NewClient(conn).Signers()
		if err != nil {
			return nil, fmt.Errorf("ssh-agent: %w", err)
		}
		if pub := st.identityPublicKey(); pub != nil {
			signers = slices.DeleteFunc(signers, func(s ssh.Signer) bool { return !bytes.Equal(s.PublicKey().Marshal(), pub) })
		}
		return signers, nil
	})
}

// identityPublicKey reads KEYREF.pub: public, so it can be read before the agent is tried.
// nil when there is no identity or no readable .pub: then every agent key is offered.
func (st *authState) identityPublicKey() []byte {
	if st.a.Identity == nil {
		return nil
	}
	path, err := expand(st.a.Identity.KeyRef)
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Clean(path + ".pub"))
	if err != nil {
		return nil
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		return nil
	}
	return pub.Marshal()
}

// keyFileMethod reads the key file only when the server asks for a public key
// after the agent could not satisfy it: x/crypto calls the callback then.
func (st *authState) keyFileMethod() ssh.AuthMethod {
	if st.a.Identity == nil {
		return nil
	}
	return ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		key, err := st.loadKey()
		if err != nil {
			st.err = err
			return nil, err
		}
		st.key = key
		s, err := ssh.NewSignerFromKey(key)
		if err != nil {
			return nil, fmt.Errorf("identity %q: %w", st.a.Identity.Name, err)
		}
		return []ssh.Signer{s}, nil
	})
}

// loadKey parses the identity's key file, asking for the passphrase when it is
// encrypted. Errors name the identity and path, never key bytes or the passphrase.
func (st *authState) loadKey() (any, error) {
	id := st.a.Identity
	path, err := expand(id.KeyRef)
	unreadable := func(err error) error { return &KeyFileError{Identity: id.Name, Path: path, Err: err} }
	if err != nil {
		path = id.KeyRef
		return nil, unreadable(fmt.Errorf("identity %q: %w", id.Name, err))
	}
	b, err := os.ReadFile(filepath.Clean(path))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, unreadable(fmt.Errorf("identity %q: key file %s does not exist", id.Name, path))
	case err != nil:
		return nil, unreadable(fmt.Errorf("identity %q: read key file %s: %w", id.Name, path, err))
	}
	defer clear(b)

	key, err := ssh.ParseRawPrivateKey(b)
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) {
		if err != nil { // the parser's error is not wrapped: it is no use to the user and could quote the file
			return nil, unreadable(fmt.Errorf("identity %q: %s is not a private key TAZsh can read", id.Name, path))
		}
		return key, nil
	}
	if !st.interactive() {
		return nil, fmt.Errorf("identity %q: key file %s is encrypted and there is no terminal to ask for the passphrase", id.Name, path)
	}
	for range maxSecretTries {
		pass, err := st.a.Prompter.Prompt(Question{Kind: PromptPassphrase, Message: fmt.Sprintf("Passphrase for %s: ", id.KeyRef), Secret: true})
		if err != nil {
			return nil, fmt.Errorf("identity %q: passphrase: %w", id.Name, err)
		}
		key, err = ssh.ParseRawPrivateKeyWithPassphrase(b, pass)
		clear(pass)
		switch {
		case err == nil:
			return key, nil
		case !errors.Is(err, x509.IncorrectPasswordError):
			return nil, unreadable(fmt.Errorf("identity %q: %s is not a private key TAZsh can read", id.Name, path))
		}
	}
	return nil, &KeyFileError{Identity: id.Name, Path: path, WrongPassphrase: true,
		Err: fmt.Errorf("identity %q: wrong passphrase for %s (%d attempts)", id.Name, path, maxSecretTries)}
}

func (st *authState) keyboardMethod() ssh.AuthMethod {
	if !st.interactive() {
		return nil
	}
	return ssh.RetryableAuthMethod(ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		// The server writes this text: name the hop, so a jump host cannot ask for the target's password.
		who := "(" + st.a.User + "@" + st.a.Host + ") "
		if text := strings.TrimSpace(name + "\n" + instruction); text != "" {
			// Every line is labelled, so a later line cannot pass for TAZsh's own text.
			st.a.Prompter.Notice(who + strings.ReplaceAll(escape(text, true), "\n", "\n"+who) + "\n")
		}
		answers := make([]string, len(questions))
		for i, q := range questions {
			b, err := st.a.Prompter.Prompt(Question{Kind: PromptKeyboardInteractive, Message: who + escape(q, false), Secret: !echos[i]})
			if err != nil {
				return nil, fmt.Errorf("keyboard-interactive: %w", err)
			}
			answers[i] = string(b) // x/crypto takes strings; the byte copy is cleared at least
			clear(b)
		}
		return answers, nil
	}), maxSecretTries)
}

// escape shows control and format characters in server text as \xNN or \uNNNN, so
// the server cannot move the cursor, rewrite the screen or talk to the terminal.
func escape(s string, keepNewlines bool) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(s, "\uFFFD") {
		switch {
		case r == '\n' && keepNewlines:
			b.WriteRune(r)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.Is(unicode.Cf, r): // e.g. U+202E, which reverses the text after it
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (st *authState) passwordMethod() ssh.AuthMethod {
	if !st.interactive() {
		return nil
	}
	return ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
		b, err := st.a.Prompter.Prompt(Question{Kind: PromptPassword, Message: fmt.Sprintf("Password for %s@%s: ", st.a.User, st.a.Host), Secret: true})
		if err != nil {
			return "", fmt.Errorf("password: %w", err)
		}
		defer clear(b)
		return string(b), nil
	}), maxSecretTries)
}

// expand resolves a leading "~/" at connect time, so the catalog stores the path as the user wrote it.
func expand(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand %s: %w", path, err)
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
}
