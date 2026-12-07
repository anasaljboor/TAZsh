//go:build windows

package sshx

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/anasaljboor/tazsh/internal/private"
)

// dialAgent connects to the ssh-agent: Windows OpenSSH's agent is a named pipe (\\.\pipe\openssh-ssh-agent);
// other paths are unix sockets, which Windows 10 and later also have. go-winio's pipe connections support
// deadlines, which the stalled-agent protection relies on.
func dialAgent(path string, timeout time.Duration) (net.Conn, error) {
	if !strings.HasPrefix(path, `\\.\pipe\`) {
		return net.DialTimeout("unix", path, timeout) //nolint:wrapcheck // the caller skips a dead agent
	}
	conn, err := winio.DialPipe(path, &timeout)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller skips a dead agent
	}
	h, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		_ = conn.Close()
		return nil, errors.New("agent pipe: no handle to check its owner")
	}
	if err := checkOwner(windows.Handle(h.Fd())); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("agent %s: %w", path, err)
	}
	return conn, nil
}

// checkOwner refuses a pipe created by another account. The OpenSSH agent service is disabled by default,
// so its pipe name is free: any local user could create it and pose as the agent (offer their keys, see
// sign requests). The real agent runs as SYSTEM, or as the user (third-party agents).
func checkOwner(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read its owner: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read its owner: %w", err)
	}
	ok, err := private.Trusted(owner)
	switch {
	case err != nil:
		return err //nolint:wrapcheck // names what failed
	case !ok:
		return fmt.Errorf("created by %s, not by you or the system", owner)
	}
	return nil
}
