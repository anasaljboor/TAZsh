//go:build unix

package private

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
	err := Check("/x/Application Support/tazsh.db", foreignFile{})
	if err == nil || !strings.Contains(err.Error(), `sudo chown $USER "/x/Application Support/tazsh.db"`) {
		t.Errorf("err = %v, want the chown hint", err)
	}
}

func TestWritableByOthersRefused(t *testing.T) {
	for _, mode := range []os.FileMode{0o620, 0o602, 0o666} {
		path := t.TempDir() + "/known_hosts"
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(path, fi); err == nil || !strings.Contains(err.Error(), `chmod go-w "`+path+`"`) {
			t.Errorf("mode %v: Check = %v, want refused with the chmod hint", mode, err)
		}
	}
}
