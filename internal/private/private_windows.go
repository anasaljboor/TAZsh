//go:build windows

package private

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// MkdirAll creates dir's missing parents as os.MkdirAll does, then dir itself with a protected DACL
// (inheritance off) granting full control to the current user, SYSTEM and Administrators only.
// Files SQLite creates in it later (-wal, -shm) inherit that DACL. An existing dir is left as it is.
func MkdirAll(dir string) error {
	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("mkdir %s: not a directory", dir)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err //nolint:wrapcheck // os errors name the path
	}
	sa, err := attributes("OICI") // inherited by everything created inside
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	if err := windows.CreateDirectory(p, sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	return nil
}

// create makes name, empty and with the private DACL, unless it exists: an existing file keeps its
// DACL (Check refuses it if it is too open; nothing is re-permissioned silently).
func create(name string) error {
	sa, err := attributes("")
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	switch {
	case errors.Is(err, windows.ERROR_FILE_EXISTS):
		return nil
	case err != nil:
		return fmt.Errorf("create %s: %w", name, err)
	}
	return windows.CloseHandle(h) //nolint:wrapcheck // nothing was written
}

// attributes is a protected DACL (P: no inherited entries) with full access (FA) for the current
// user, SYSTEM (SY) and Administrators (BA); flags are the ACE inheritance flags ("OICI" for directories).
func attributes(flags string) (*windows.SecurityAttributes, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;%[1]s;FA;;;%[2]s)(A;%[1]s;FA;;;SY)(A;%[1]s;FA;;;BA)", flags, user))
	if err != nil {
		return nil, fmt.Errorf("security descriptor: %w", err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

func currentUser() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("current user: %w", err)
	}
	return u.User.Sid, nil
}

// Check refuses a file or directory whose owner is not the current user (or SYSTEM or
// Administrators), or whose DACL lets anyone else in: they could read the catalog, or add a host key.
// Deny entries and entries that only apply to children (inherit-only) grant nothing here and are skipped.
func Check(path string, fi os.FileInfo) error {
	user, err := currentUser()
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("open %s: read its permissions: %w", path, err)
	}
	me := account(user)
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("open %s: read its owner: %w", path, err)
	}
	if !trusted(owner, user) {
		return fmt.Errorf(`open %s: owned by %s; it must be yours (run as administrator: icacls "%s" /setowner "%s")`,
			path, account(owner), path, me)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil { // no DACL or a null DACL: everyone has full access
		return fmt.Errorf("open %s: anyone can access it; run: %s", path, fix(path, fi.IsDir(), me, ""))
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("open %s: read its permissions: %w", path, err)
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Mask == 0 {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE { // object and callback entries: not used on files
			return fmt.Errorf("open %s: unexpected permission entry (type %d); run: %s", path, ace.Header.AceType, fix(path, fi.IsDir(), me, ""))
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) // #nosec G103 -- the SID follows the header, as GetAce lays it out
		if !trusted(sid, user) {
			who := account(sid)
			return fmt.Errorf("open %s: %s can access it; it must be private to you; run: %s", path, who, fix(path, fi.IsDir(), me, who))
		}
	}
	return nil
}

// Tighten does nothing on Windows: Check refuses an open DACL instead of changing it.
func Tighten(*os.File) error { return nil }

// Trusted reports whether sid is the current user, SYSTEM or Administrators: the accounts that may own
// what TAZsh relies on (its private files, the ssh-agent's pipe).
func Trusted(sid *windows.SID) (bool, error) {
	user, err := currentUser()
	if err != nil {
		return false, err
	}
	return trusted(sid, user), nil
}

func trusted(sid, user *windows.SID) bool {
	return sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

// account is DOMAIN\name for messages, or the SID string when it has no name.
func account(sid *windows.SID) string {
	name, domain, _, err := sid.LookupAccount("")
	switch {
	case err != nil:
		return sid.String()
	case domain == "":
		return name
	}
	return domain + `\` + name
}

// fix is the icacls command that makes path private to me, removing other if it is named.
// Quoted for cmd and PowerShell alike; a Windows path cannot contain a double quote.
func fix(path string, dir bool, me, other string) string {
	full := "F"
	if dir {
		full = "(OI)(CI)F" // files created inside inherit it
	}
	cmd := fmt.Sprintf(`icacls "%s" /inheritance:r /grant:r "%s:%s" /grant:r "SYSTEM:%[3]s" /grant:r "Administrators:%[3]s"`, path, me, full)
	if other != "" {
		cmd += fmt.Sprintf(` /remove "%s"`, other)
	}
	return cmd
}
