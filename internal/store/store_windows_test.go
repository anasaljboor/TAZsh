//go:build windows

package store

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// grantUsers lets BUILTIN\Users read path (by SID, so the system language does not matter).
func grantUsers(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-5-32-545:R").CombinedOutput(); err != nil { //nolint:gosec // test's own temp path
		t.Fatalf("icacls: %v %s", err, out)
	}
}

func TestDatabaseOpenToUsersRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tazsh", "tazsh.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	for _, p := range []string{path, filepath.Dir(path)} {
		grantUsers(t, p)
		if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "can access it") || !strings.Contains(err.Error(), `icacls "`+p+`"`) {
			t.Errorf("%s readable by Users: Open = %v, want refused with the icacls hint", p, err)
		}
	}
}
