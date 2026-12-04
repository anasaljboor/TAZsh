//go:build unix

package store

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// foreignFile is a FileInfo owned by another user: tests cannot chown without root.
type foreignFile struct{}

func (foreignFile) Name() string       { return "tazsh.db" }
func (foreignFile) Size() int64        { return 0 }
func (foreignFile) Mode() os.FileMode  { return 0o600 }
func (foreignFile) ModTime() time.Time { return time.Time{} }
func (foreignFile) IsDir() bool        { return false }
func (foreignFile) Sys() any           { return &syscall.Stat_t{Uid: uint32(os.Getuid()) + 1} } //nolint:gosec // test uid, no overflow in practice

func TestForeignOwnerGetsChownHint(t *testing.T) {
	// A space, as in the default macOS path: the hint must still work when pasted into a shell.
	err := checkOwner("/x/Application Support/tazsh.db", foreignFile{})
	if err == nil || !strings.Contains(err.Error(), `sudo chown $USER "/x/Application Support/tazsh.db"`) {
		t.Errorf("err = %v, want the chown hint", err)
	}
}
