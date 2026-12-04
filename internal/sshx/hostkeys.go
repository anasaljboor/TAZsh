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
)

// HostKeys checks server host keys against two known_hosts files. TAZsh reads
// the user's file and never writes it; new keys go to TAZsh's own file only.
type HostKeys struct {
	UserFile string   // e.g. ~/.ssh/known_hosts: read only, may be missing or ""
	OwnFile  string   // $TAZSH_HOME/known_hosts: created 0600 when the user trusts a key
	Prompter Prompter // asks before trusting an unknown host; nil = never trust
}

// db parses the files that exist. It is built on every check, so a key
// trusted a moment ago (or by another hop of the same chain) is seen.
func (h *HostKeys) db() (ssh.HostKeyCallback, error) {
	var files []string
	for _, f := range []string{h.UserFile, h.OwnFile} {
		if f == "" {
			continue
		}
		if _, err := os.Stat(f); err == nil {
			files = append(files, f)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("known hosts %s: %w", f, err)
		}
	}
	cb, err := knownhosts.New(files...)
	if err != nil {
		return nil, fmt.Errorf("known hosts: %w", err)
	}
	return cb, nil
}

// Callback checks a hop's host key; hostname is the "host:port" the hop was dialed with.
//   - known and matching: accept
//   - unknown: ask the user (interactive only); "yes" records it in OwnFile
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
			return fmt.Errorf("host key of %s is revoked (%s:%d); refusing to connect",
				hostname, revoked.Revoked.Filename, revoked.Revoked.Line)
		case errors.As(err, &keyErr) && len(keyErr.Want) > 0:
			return mismatch(hostname, key, keyErr.Want)
		case errors.As(err, &keyErr):
			return h.trust(hostname, key)
		}
		return fmt.Errorf("check host key of %s: %w", hostname, err)
	}
}

func mismatch(hostname string, key ssh.PublicKey, want []knownhosts.KnownKey) error {
	var b strings.Builder
	fmt.Fprintf(&b, "HOST KEY MISMATCH for %s: the server offered %s %s, which is not the key on record:",
		hostname, key.Type(), ssh.FingerprintSHA256(key))
	for _, w := range want {
		fmt.Fprintf(&b, "\n  %s:%d  %s %s", w.Filename, w.Line, w.Key.Type(), ssh.FingerprintSHA256(w.Key))
	}
	b.WriteString("\nSomeone may be intercepting the connection. If the host key really changed, " +
		"remove that line from the file and connect again.")
	return errors.New(b.String())
}

func (h *HostKeys) trust(hostname string, key ssh.PublicKey) error {
	fp := ssh.FingerprintSHA256(key)
	if h.Prompter == nil || !h.Prompter.Interactive() {
		return fmt.Errorf("unknown host key for %s (%s %s); connect once from a terminal to check and trust it",
			hostname, key.Type(), fp)
	}
	answer, err := h.Prompter.Prompt(fmt.Sprintf("The host %s is not known yet.\n%s key fingerprint is %s.\n"+
		`Trust this host key? Type "yes" to continue: `, knownhosts.Normalize(hostname), key.Type(), fp), false)
	if err != nil {
		return fmt.Errorf("unknown host key for %s: %w", hostname, err)
	}
	if string(answer) != "yes" {
		return fmt.Errorf("host key of %s not trusted; nothing was recorded", hostname)
	}
	return h.record(hostname, key)
}

// record appends the key to OwnFile, creating it 0600.
func (h *HostKeys) record(hostname string, key ssh.PublicKey) error {
	if h.OwnFile == "" {
		return errors.New("no known_hosts file to record the host key in")
	}
	if err := os.MkdirAll(filepath.Dir(h.OwnFile), 0o700); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	if fi, err := os.Lstat(h.OwnFile); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("record host key: %s is not a regular file", h.OwnFile)
	}
	f, err := os.OpenFile(h.OwnFile, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key) + "\n"
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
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
