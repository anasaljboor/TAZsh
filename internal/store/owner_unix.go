//go:build unix

package store

import (
	"fmt"
	"os"
	"syscall"
)

// checkOwner refuses a file or directory that another user owns: TAZSH_HOME must be private.
func checkOwner(path string, fi os.FileInfo) error {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int64(st.Uid) != int64(os.Getuid()) {
		// The usual cause is a backup restored with sudo, which leaves root as owner.
		return fmt.Errorf("open %s: owned by another user; the database must be in a private directory you own "+
			"(restored it with sudo? run: sudo chown $USER %q)", path, path) // quoted: the macOS path has a space
	}
	return nil
}
