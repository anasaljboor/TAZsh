//go:build !unix

package main

import (
	"os"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// shortcut: no window-size forwarding off unix (no SIGWINCH); poll the size when the Windows build ships.
func watchResize(*os.File, func(), func(*pb.TerminalSize)) (stop func()) { return func() {} }
