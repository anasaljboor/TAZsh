//go:build !unix

package store

import "os"

// shortcut: no owner check off unix (Windows uses ACLs, not uid and mode bits); add one when the Windows build ships.
func checkOwner(string, os.FileInfo) error { return nil }
