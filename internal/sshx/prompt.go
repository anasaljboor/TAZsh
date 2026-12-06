// Package sshx connects to hosts over SSH: host keys, authentication, jump
// chains and sessions. It reads key files and talks to the network, so the
// security rules in CLAUDE.md apply in full.
package sshx

import "errors"

// ErrNotInteractive means there is no one to ask.
var ErrNotInteractive = errors.New("not interactive: no terminal to ask on")

// PromptKind says what a question is for, so a front end can show it fittingly.
type PromptKind int

// The kinds of question sshx asks.
const (
	PromptHostKey PromptKind = iota + 1
	PromptPassphrase
	PromptPassword
	PromptKeyboardInteractive
)

// HostKeyInfo is the unknown host key a PromptHostKey question is about.
type HostKeyInfo struct {
	Host        string // as known_hosts records it, e.g. "[10.0.0.5]:2222"
	Type        string // e.g. "ssh-ed25519"
	Fingerprint string // SHA256:...
}

// Question is what sshx asks the user. Message is the full question, ready to show.
type Question struct {
	Kind    PromptKind
	Message string
	Secret  bool         // do not echo the answer
	HostKey *HostKeyInfo // PromptHostKey only
}

// Prompter asks the user a question. Callers zero the returned bytes when done.
// Front ends bring their own (a terminal, a dialog); tests answer through theirs.
type Prompter interface {
	Interactive() bool
	Prompt(q Question) ([]byte, error)
	// ConfirmHostKey asks q (PromptHostKey) and is true only when the user confirmed exactly
	// q.HostKey's fingerprint. Anything else, including an error, means "not trusted".
	ConfirmHostKey(q Question) (bool, error)
	Notice(msg string) // shows msg without asking anything
}
