//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/anasaljboor/tazsh/internal/sshx"
)

// watchResize sends f's new size on every SIGWINCH until stop is called.
func watchResize(f *os.File, restore func()) (sizes <-chan sshx.Size, stop func()) {
	sig := make(chan os.Signal, 1)
	out := make(chan sshx.Size)
	done := make(chan struct{})
	signal.Notify(sig, syscall.SIGWINCH)
	go func() {
		defer guard(restore)
		for {
			select {
			case <-done:
				return
			case <-sig:
				if z := terminalSize(f); z != (sshx.Size{}) {
					select {
					case out <- z:
					case <-done:
						return
					}
				}
			}
		}
	}()
	return out, func() {
		signal.Stop(sig)
		close(done)
	}
}
