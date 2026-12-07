//go:build unix

package sshx

import (
	"os"
	"strings"
	"testing"

	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

func TestOwnKnownHostsWritableByOthersRefused(t *testing.T) {
	hk := hostKeys(t, &fakePrompter{interactive: true, answers: []string{"yes"}})
	key := sshxtest.NewSigner(t).PublicKey()
	if err := hk.Callback()("db.example.test:22", remote, key); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hk.OwnFile, 0o666); err != nil { //nolint:gosec // deliberately shared: the check must refuse it
		t.Fatal(err)
	}
	// Even a key it already holds is not accepted from a file others could have written to.
	err := hk.Callback()("db.example.test:22", remote, key)
	if err == nil || !strings.Contains(err.Error(), "chmod go-w") {
		t.Errorf("Callback = %v, want refused with the chmod hint", err)
	}
}
