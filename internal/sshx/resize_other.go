//go:build !unix

package sshx

import "golang.org/x/crypto/ssh"

// shortcut: no window-size forwarding off unix (no SIGWINCH); poll term.GetSize when the Windows build ships.
func watchResize(int, *ssh.Session, func()) (stop func()) { return func() {} }
