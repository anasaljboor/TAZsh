package sshx

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/anasaljboor/tazsh/internal/core"
	"github.com/anasaljboor/tazsh/internal/private"
)

// HostKeys checks server host keys against two known_hosts files. TAZsh reads
// the user's file and never writes it; new keys go to TAZsh's own file only.
type HostKeys struct {
	UserFile string   // e.g. ~/.ssh/known_hosts: read only, may be missing or ""
	OwnFile  string   // $TAZSH_HOME/known_hosts: created private to the user when the user trusts a key
	Prompter Prompter // asks before trusting an unknown host; nil = never trust
}

// db parses the files that exist. It is built on every check, so a key
// trusted a moment ago (or by another hop of the same chain) is seen.
// OwnFile is refused when someone else owns it or can access it: they could add a host key.
func (h *HostKeys) db() (ssh.HostKeyCallback, error) {
	var files []string
	for _, f := range []string{h.UserFile, h.OwnFile} {
		if f == "" {
			continue
		}
		fi, err := os.Stat(f)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return nil, fmt.Errorf("known hosts %s: %w", f, err)
		}
		if f == h.OwnFile {
			if err := private.Check(f, fi); err != nil {
				return nil, fmt.Errorf("known hosts: %w", err)
			}
		}
		files = append(files, f)
	}
	cb, err := knownhosts.New(files...)
	if err != nil {
		return nil, fmt.Errorf("known hosts: %w", err)
	}
	return cb, nil
}

// Callback checks a hop's host key; hostname is the "host:port" the hop was dialed with.
//   - known and matching: accept
//   - unknown: ask the user (interactive only); a confirmation of its fingerprint records it in OwnFile
//   - mismatch or revoked: refuse. Nothing overrides this; the user edits the file.
//
// A hostname that known_hosts would read as a pattern ("db,*") is refused first:
// recorded, it would trust this key for other hosts.
func (h *HostKeys) Callback() ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		host, _, err := net.SplitHostPort(hostname)
		if err == nil {
			err = core.CheckAddress(host)
		}
		if err != nil {
			return fmt.Errorf("check host key of %q: %w", hostname, err)
		}
		check, err := h.db()
		if err != nil {
			return err
		}
		err = check(hostname, remote, key)
		var keyErr *knownhosts.KeyError
		var revoked *knownhosts.RevokedError
		switch {
		case err == nil:
			return nil
		case errors.As(err, &revoked):
			return &HostKeyMismatchError{Host: hostname, Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key),
				Known: knownKeys([]knownhosts.KnownKey{revoked.Revoked}), Revoked: true}
		case errors.As(err, &keyErr) && len(keyErr.Want) > 0:
			return &HostKeyMismatchError{Host: hostname, Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key),
				Known: knownKeys(keyErr.Want)}
		case errors.As(err, &keyErr):
			return h.trust(hostname, key)
		}
		return fmt.Errorf("check host key of %s: %w", hostname, err)
	}
}

// KnownKey is a host key on record: the known_hosts file and line it is on.
type KnownKey struct {
	File        string
	Line        int
	Type        string
	Fingerprint string
}

func knownKeys(want []knownhosts.KnownKey) []KnownKey {
	known := make([]KnownKey, len(want))
	for i, w := range want {
		known[i] = KnownKey{File: w.Filename, Line: w.Line, Type: w.Key.Type(), Fingerprint: ssh.FingerprintSHA256(w.Key)}
	}
	return known
}

// HostKeyMismatchError means the server offered a key other than the one on record,
// or a revoked key. It is never a question and nothing overrides it: the user edits the file.
type HostKeyMismatchError struct {
	Host        string // "host:port" as dialed
	Type        string // the key the server offered
	Fingerprint string
	Known       []KnownKey // what the files expect; the revoked entry when Revoked
	Revoked     bool
}

func (e *HostKeyMismatchError) Error() string {
	if e.Revoked && len(e.Known) == 0 {
		return fmt.Sprintf("host key of %s is revoked; refusing to connect", e.Host)
	}
	if e.Revoked {
		return fmt.Sprintf("host key of %s is revoked (%s:%d); refusing to connect", e.Host, e.Known[0].File, e.Known[0].Line)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "HOST KEY MISMATCH for %s: the server offered %s %s, which is not the key on record:",
		e.Host, e.Type, e.Fingerprint)
	for _, k := range e.Known {
		fmt.Fprintf(&b, "\n  %s:%d  %s %s", k.File, k.Line, k.Type, k.Fingerprint)
	}
	b.WriteString("\nSomeone may be intercepting the connection. If the host key really changed, " +
		"remove that line from the file and connect again.")
	return b.String()
}

// ErrHostKeyUnknown means a host key was not on record and was not trusted:
// no one to ask, the user said no, or the question could not be answered.
var ErrHostKeyUnknown = errors.New("unknown host key")

// notTrusted carries its own text and matches ErrHostKeyUnknown.
type notTrusted string

func (e notTrusted) Error() string      { return string(e) }
func (notTrusted) Is(target error) bool { return target == ErrHostKeyUnknown }

func (h *HostKeys) trust(hostname string, key ssh.PublicKey) error {
	fp := ssh.FingerprintSHA256(key)
	if h.Prompter == nil || !h.Prompter.Interactive() {
		return fmt.Errorf("%w for %s (%s %s); connect once from a terminal to check and trust it",
			ErrHostKeyUnknown, hostname, key.Type(), fp)
	}
	host := knownhosts.Normalize(hostname)
	ok, err := h.Prompter.ConfirmHostKey(Question{Kind: PromptHostKey, HostKey: &HostKeyInfo{Host: host, Type: key.Type(), Fingerprint: fp},
		Message: fmt.Sprintf("The host %s is not known yet.\n%s key fingerprint is %s.\n"+
			`Trust this host key? Type "yes" to continue: `, host, key.Type(), fp)})
	if err != nil {
		return fmt.Errorf("%w for %s: %w", ErrHostKeyUnknown, hostname, err)
	}
	if !ok {
		return notTrusted(fmt.Sprintf("host key of %s not trusted; nothing was recorded", hostname))
	}
	return h.record(hostname, key)
}

// record appends the key to OwnFile, creating it private to the user.
func (h *HostKeys) record(hostname string, key ssh.PublicKey) error {
	if h.OwnFile == "" {
		return errors.New("no known_hosts file to record the host key in")
	}
	if err := private.MkdirAll(filepath.Dir(h.OwnFile)); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	if fi, err := os.Lstat(h.OwnFile); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("record host key: %s is not a regular file", h.OwnFile)
	}
	f, err := private.OpenFile(h.OwnFile, os.O_RDWR|os.O_APPEND|os.O_CREATE)
	if err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	if err := private.Check(h.OwnFile, fi); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	if err := private.Tighten(f); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key) + "\n"
	if fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("record host key: %w", err)
		}
		if last[0] != '\n' { // a hand-edited file without a final newline
			line = "\n" + line
		}
	}
	if _, err := f.WriteString(line); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	return nil
}

// Algorithms returns the host key algorithms for the key types already known
// for hostname, so a server that also has another key type is not reported as
// a mismatch. For an unknown host it returns nil: the library defaults.
func (h *HostKeys) Algorithms(hostname string) ([]string, error) {
	check, err := h.db()
	if err != nil {
		return nil, err
	}
	// A fresh key matches nothing, so the KeyError lists every key on record.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("host key algorithms: %w", err)
	}
	probe, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		return nil, fmt.Errorf("host key algorithms: %w", err)
	}
	var keyErr *knownhosts.KeyError
	if !errors.As(check(hostname, &net.TCPAddr{IP: net.IPv4zero}, probe), &keyErr) {
		return nil, nil
	}
	var algos []string
	for _, w := range keyErr.Want {
		for _, a := range algorithmsFor(w.Key.Type()) {
			if !slices.Contains(algos, a) {
				algos = append(algos, a)
			}
		}
	}
	return algos, nil
}

// algorithmsFor maps a key type to the signature algorithms a server uses for it.
// ssh-rsa (SHA-1) is left out: x/crypto does not offer it by default either.
func algorithmsFor(keyType string) []string {
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return []string{keyType}
}
