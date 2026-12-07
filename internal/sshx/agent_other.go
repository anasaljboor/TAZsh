//go:build !windows

package sshx

import (
	"net"
	"time"
)

// dialAgent connects to the ssh-agent's unix socket.
func dialAgent(path string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("unix", path, timeout) //nolint:wrapcheck // the caller skips a dead agent
}
