//go:build !unix

package main

import (
	"os"
	"time"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// watchResize polls f's size (there is no SIGWINCH off unix) and calls resized on every change until stop is called.
func watchResize(f *os.File, restore func(), resized func(*pb.TerminalSize)) (stop func()) {
	return pollResize(func() *pb.TerminalSize { return terminalSize(f) }, 250*time.Millisecond, restore, resized)
}

// pollResize calls size every interval and resized when the result differs from the last one.
func pollResize(size func() *pb.TerminalSize, every time.Duration, restore func(), resized func(*pb.TerminalSize)) (stop func()) {
	done := make(chan struct{})
	last := size()
	go func() {
		defer guard(restore)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if z := size(); z != nil && (z.GetCols() != last.GetCols() || z.GetRows() != last.GetRows()) {
					last = z
					resized(z)
				}
			}
		}
	}()
	return func() { close(done) }
}
