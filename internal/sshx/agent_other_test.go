//go:build !windows

package sshx

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// agentListener listens on a unix socket in a short temp path: macOS limits socket paths to 104 bytes.
func agentListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ag")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	return ln, sock
}
