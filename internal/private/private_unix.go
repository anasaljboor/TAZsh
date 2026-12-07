//go:build unix

package private

import (
	"fmt"
	"os"
	"syscall"
)

// MkdirAll creates dir and its missing parents with mode 0700.
func MkdirAll(dir string) error { return os.MkdirAll(dir, 0o700) } //nolint:wrapcheck // os errors name the path

// create is left to os.OpenFile: mode 0600 (less the umask) applies to a new file only.
func create(string) error { return nil }

// Check refuses a file or directory that another user owns or that other users can write to: they could
// change the file (add a host key) or swap the files in the directory (the database's -wal and -shm included).
func Check(path string, fi os.FileInfo) error {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int64(st.Uid) != int64(os.Getuid()) {
		// The usual cause is a backup restored with sudo, which leaves root as owner.
		return fmt.Errorf("open %s: owned by another user; the database must be in a private directory you own "+
			"(restored it with sudo? run: sudo chown $USER %q)", path, path) // quoted: the macOS path has a space
	}
	if fi.Mode().Perm()&0o022 != 0 {
		what := "file"
		if fi.IsDir() {
			what = "directory"
		}
		return fmt.Errorf("open %s: %s is writable by other users; run: chmod go-w %q", path, what, path)
	}
	return nil
}

// Tighten sets mode 0600 on a file that group or others can use.
func Tighten(f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err //nolint:wrapcheck // os errors name the path
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return nil
	}
	return f.Chmod(0o600) //nolint:wrapcheck // os errors name the path
}
