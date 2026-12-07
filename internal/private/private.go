// Package private creates and checks the files only the current user may use: the catalog database,
// its directory and TAZsh's own known_hosts. On unix that is the owner and mode bits; on Windows the
// owner and the DACL, the rule OpenSSH for Windows applies to key files.
package private

import (
	"os"
	"path/filepath"
)

// OpenFile opens name like os.OpenFile. A file that O_CREATE creates is private from the start:
// mode 0600 on unix, a protected DACL (current user, SYSTEM, Administrators) on Windows.
// Errors are os.OpenFile's (they name the path); callers add what they were doing.
func OpenFile(name string, flag int) (*os.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := create(name); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(filepath.Clean(name), flag, 0o600) //nolint:wrapcheck // see above
}
