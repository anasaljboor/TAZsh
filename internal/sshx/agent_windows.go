//go:build windows

package sshx

import (
	"net"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

// dialAgent connects to the ssh-agent: Windows OpenSSH's agent is a named pipe (\\.\pipe\openssh-ssh-agent);
// other paths are unix sockets, which Windows 10 and later also have. go-winio's pipe connections support
// deadlines, which the stalled-agent protection relies on.
func dialAgent(path string, timeout time.Duration) (net.Conn, error) {
	if strings.HasPrefix(path, `\\.\pipe\`) {
		return winio.DialPipe(path, &timeout) //nolint:wrapcheck // the caller skips a dead agent
	}
	return net.DialTimeout("unix", path, timeout) //nolint:wrapcheck // the caller skips a dead agent
}
