//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// watchResize calls resized with f's new size on every SIGWINCH until stop is called.
func watchResize(f *os.File, restore func(), resized func(*pb.TerminalSize)) (stop func()) {
	sig := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(sig, syscall.SIGWINCH)
	go func() {
		defer guard(restore)
		for {
			select {
			case <-done:
				return
			case <-sig:
				if z := terminalSize(f); z != nil {
					resized(z)
				}
			}
		}
	}()
	return func() {
		signal.Stop(sig)
		close(done)
	}
}
