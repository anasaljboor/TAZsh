//go:build windows

package main

import (
	"os"

	"golang.org/x/term"
)

// consoleSize is the console's size, read from its output buffer (CONOUT$): stdout may be redirected to a file.
func consoleSize() (w, h int, err error) {
	f, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		return 0, 0, err //nolint:wrapcheck // the caller only needs to know there is no size
	}
	defer func() { _ = f.Close() }()
	return term.GetSize(int(f.Fd())) //nolint:gosec,wrapcheck // a handle fits in an int; see above
}
