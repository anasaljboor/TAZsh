//go:build windows

package private

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// entries lists the DACL of path as SID strings, and whether it is protected (no inherited entries).
func entries(t *testing.T, path string) ([]string, bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var sids []string
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask&windows.GENERIC_ALL == 0 && ace.Mask != 0x1f01ff {
			t.Errorf("%s: entry %d is type %d mask %#x, want full access", path, i, ace.Header.AceType, ace.Mask)
		}
		sids = append(sids, (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()) //nolint:gosec // the SID follows the header, as GetAce lays it out
	}
	slices.Sort(sids)
	return sids, control&windows.SE_DACL_PROTECTED != 0
}

func TestCreatedPrivate(t *testing.T) {
	u, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"S-1-5-18", "S-1-5-32-544", u.String()} // SYSTEM, Administrators, me
	slices.Sort(want)

	dir := filepath.Join(t.TempDir(), "tazsh")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	f, err := OpenFile(filepath.Join(dir, "tazsh.db"), os.O_RDWR|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	// A file created later by someone else (SQLite's -wal) inherits the directory's entries.
	if err := os.WriteFile(filepath.Join(dir, "tazsh.db-wal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join(dir, "tazsh.db"), filepath.Join(dir, "tazsh.db-wal")} {
		got, protected := entries(t, p)
		if !slices.Equal(got, want) {
			t.Errorf("%s: DACL %v, want %v", p, got, want)
		}
		if p != filepath.Join(dir, "tazsh.db-wal") && !protected {
			t.Errorf("%s: DACL inherits from its parent", p)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(p, fi); err != nil {
			t.Errorf("Check(%s) = %v", p, err)
		}
	}
}

func TestOpenFileKeepsExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte("# mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := entries(t, path)
	f, err := OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	after, _ := entries(t, path)
	b, _ := os.ReadFile(path) //nolint:gosec // test reads its own temp file
	if !slices.Equal(before, after) || string(b) != "# mine\n" {
		t.Errorf("existing file changed: DACL %v -> %v, content %q", before, after, b)
	}
}

func TestOpenToUsersRefused(t *testing.T) {
	for _, dir := range []bool{false, true} {
		p := filepath.Join(t.TempDir(), "tazsh")
		var err error
		if dir {
			err = MkdirAll(p)
		} else {
			var f *os.File
			if f, err = OpenFile(p, os.O_RDWR|os.O_CREATE); err == nil {
				err = f.Close()
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		// *S-1-5-32-545 is BUILTIN\Users, named by SID so the test does not depend on the system language.
		if out, err := exec.Command("icacls", p, "/grant", "*S-1-5-32-545:R").CombinedOutput(); err != nil { //nolint:gosec // test's own temp path
			t.Fatalf("icacls: %v %s", err, out)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		err = Check(p, fi)
		hint := `icacls "` + p + `" /inheritance:r /grant:r "`
		if err == nil || !strings.Contains(err.Error(), "can access it") || !strings.Contains(err.Error(), hint) ||
			!strings.Contains(err.Error(), `/remove "`) || dir != strings.Contains(err.Error(), "(OI)(CI)F") {
			t.Errorf("dir=%v: Check = %v, want refused with the icacls hint", dir, err)
		}
	}
}
