//go:build !windows

package main

import "errors"

// consoleSize is only needed on Windows: elsewhere the terminal on stdin has a size.
func consoleSize() (w, h int, err error) { return 0, 0, errors.New("no console") }
