//go:build !unix

package main

import (
	"os"

	"github.com/anasaljboor/tazsh/internal/sshx"
)

// shortcut: no window-size forwarding off unix (no SIGWINCH); poll the size when the Windows build ships.
func watchResize(*os.File, func()) (<-chan sshx.Size, func()) { return nil, func() {} }
