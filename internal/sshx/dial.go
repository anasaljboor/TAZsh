package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/anasaljboor/tazsh/internal/core"
)

const (
	defaultTimeout   = 10 * time.Second
	defaultKeepAlive = 30 * time.Second
	maxMissedAlive   = 3
)

// Options configure Dial.
type Options struct {
	HostKeys    *HostKeys                  // required: there is no way to skip host-key checking
	Prompter    Prompter                   // passphrases and passwords; nil = never prompt
	AgentSocket string                     // SSH_AUTH_SOCK; "" = no agent
	Name        func(hostID string) string // display name of a host; nil = its ID
	Timeout     time.Duration              // per hop, TCP + handshake, not counting time spent answering prompts; 0 = 10s
	KeepAlive   time.Duration              // keepalive interval on the target; 0 = 30s
}

// Client is a connection to the target host through its jump chain.
type Client struct {
	*ssh.Client               // the target
	hops        []*ssh.Client // jump hosts, outermost first

	stopCtx   func() bool // guarded by mu: a cancel can close the client before Dial sets it
	stopAlive chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error

	mu       sync.Mutex
	aliveErr error
}

// Dial connects to cfg's target through every hop of cfg.JumpChain, checking
// each hop's host key with its own address. ctx cancels the whole chain, during
// the dial and after it; Close closes every hop.
func Dial(ctx context.Context, cfg core.EffectiveConfig, opt Options) (*Client, error) {
	if opt.HostKeys == nil {
		return nil, errors.New("dial: no host keys to check against")
	}
	if opt.Timeout <= 0 {
		opt.Timeout = defaultTimeout
	}
	if opt.KeepAlive <= 0 {
		opt.KeepAlive = defaultKeepAlive
	}
	hops := append(slices.Clone(cfg.JumpChain), cfg)
	var clients []*ssh.Client
	closeAll := func() {
		for _, c := range slices.Backward(clients) {
			_ = c.Close()
		}
	}
	for i, hop := range hops {
		addr := net.JoinHostPort(hop.Address, strconv.Itoa(hop.Port))
		label := hopLabel(i, len(hops), opt.name(hop.HostID), addr)
		var prev *ssh.Client
		if i > 0 {
			prev = clients[i-1]
		}
		c, err := dialHop(ctx, prev, addr, hop, opt)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		clients = append(clients, c)
	}

	c := &Client{Client: clients[len(clients)-1], hops: clients[:len(clients)-1], stopAlive: make(chan struct{})}
	c.wg.Add(1) // before the AfterFunc: a cancelled ctx runs Close, and its wg.Wait, at once
	go c.keepAlive(opt.KeepAlive)
	c.mu.Lock()
	c.stopCtx = context.AfterFunc(ctx, func() { _ = c.Close() })
	c.mu.Unlock()
	if err := ctx.Err(); err != nil { // cancelled after the last handshake: report it, not a closed client
		_ = c.Close()
		return nil, fmt.Errorf("dial: %w", err)
	}
	return c, nil
}

func (o Options) name(hostID string) string {
	if o.Name == nil {
		return hostID
	}
	return o.Name(hostID)
}

// hopLabel names a hop in errors: "jump 1/2 (acme / bastion, 10.0.0.1:22)" or "target (db-1, 10.0.0.5:22)".
func hopLabel(i, n int, name, addr string) string {
	if i == n-1 {
		return fmt.Sprintf("target (%s, %s)", name, addr)
	}
	return fmt.Sprintf("jump %d/%d (%s, %s)", i+1, n-1, name, addr)
}

// dialHop opens TCP to addr (directly, or through prev) and runs the SSH handshake.
// The timeout stops while the user answers a prompt, so typing a passphrase never times out.
func dialHop(ctx context.Context, prev *ssh.Client, addr string, hop core.EffectiveConfig, opt Options) (*ssh.Client, error) {
	tcpCtx, cancel := context.WithTimeout(ctx, opt.Timeout)
	var conn net.Conn
	var err error
	if prev == nil {
		conn, err = (&net.Dialer{}).DialContext(tcpCtx, "tcp", addr)
	} else {
		conn, err = prev.DialContext(tcpCtx, "tcp", addr)
	}
	cancel()
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}

	// NewClientConn takes no context: closing conn is what ends a stuck handshake.
	var timedOut bool
	var timerMu sync.Mutex
	timer := time.AfterFunc(opt.Timeout, func() {
		timerMu.Lock()
		timedOut = true
		timerMu.Unlock()
		_ = conn.Close()
	})
	defer timer.Stop()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	hk := *opt.HostKeys
	hk.Prompter = pausing(hk.Prompter, timer, opt.Timeout)
	algos, err := hk.Algorithms(addr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	auth := Auth{User: hop.User, Host: opt.name(hop.HostID), Identity: hop.Identity,
		AgentSocket: opt.AgentSocket, Prompter: pausing(opt.Prompter, timer, opt.Timeout), Timeout: opt.Timeout}
	cb, done := auth.Methods()
	defer done()
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: hop.User, AuthCallback: cb, HostKeyCallback: hk.Callback(), HostKeyAlgorithms: algos,
	})
	if err != nil {
		_ = conn.Close()
		timerMu.Lock()
		defer timerMu.Unlock()
		switch {
		case ctx.Err() != nil:
			return nil, fmt.Errorf("handshake: %w", ctx.Err())
		case timedOut:
			return nil, fmt.Errorf("handshake: timed out after %s", opt.Timeout)
		}
		var ae *AuthError
		if errors.As(err, &ae) { // already says all there is: drop x/crypto's "handshake failed" prefix
			return nil, ae
		}
		return nil, fmt.Errorf("handshake: %w", err)
	}
	return ssh.NewClient(sc, chans, reqs), nil
}

// pausing wraps p so the handshake timer stops while the user is answering.
func pausing(p Prompter, timer *time.Timer, d time.Duration) Prompter {
	if p == nil {
		return nil
	}
	return pausedPrompter{p, timer, d}
}

type pausedPrompter struct {
	Prompter
	timer *time.Timer
	d     time.Duration
}

// Prompt pauses a running handshake timer. After the handshake (a re-key) the timer is stopped
// and stays stopped: re-arming it would close a working connection.
func (p pausedPrompter) Prompt(q Question) ([]byte, error) {
	if p.timer.Stop() {
		defer p.timer.Reset(p.d)
	}
	return p.Prompter.Prompt(q) //nolint:wrapcheck // the Prompter's error is passed through as is
}

func (p pausedPrompter) ConfirmHostKey(q Question) (bool, error) {
	if p.timer.Stop() {
		defer p.timer.Reset(p.d)
	}
	return p.Prompter.ConfirmHostKey(q) //nolint:wrapcheck // the Prompter's error is passed through as is
}

// keepAlive sends keepalive@openssh.com every interval; after 3 missed replies it closes the connection.
func (c *Client) keepAlive(interval time.Duration) {
	defer c.wg.Done()
	t := time.NewTicker(interval)
	defer t.Stop()
	missed := 0
	for {
		select {
		case <-c.stopAlive:
			return
		case <-t.C:
		}
		reply := make(chan error, 1)
		go func() {
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			reply <- err
		}()
		select {
		case <-c.stopAlive:
			return
		case err := <-reply:
			if err != nil {
				missed++
			} else {
				missed = 0
			}
		case <-time.After(interval):
			missed++
		}
		if missed >= maxMissedAlive {
			c.mu.Lock()
			c.aliveErr = fmt.Errorf("connection lost: no reply to %d keepalives", maxMissedAlive)
			c.mu.Unlock()
			go func() { _ = c.Close() }() // Close waits for this goroutine
			return
		}
	}
}

// Err reports why the connection was closed from this side, if it was: a lost keepalive.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.aliveErr
}

// Close closes the target, then every jump host in reverse order.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		stop := c.stopCtx
		c.mu.Unlock()
		if stop != nil {
			stop()
		}
		close(c.stopAlive)
		var errs []error
		closeOne := func(h *ssh.Client) {
			if err := h.Close(); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) {
				errs = append(errs, err)
			}
		}
		closeOne(c.Client)
		for _, h := range slices.Backward(c.hops) {
			closeOne(h)
		}
		c.wg.Wait()
		c.closeErr = errors.Join(errs...)
	})
	return c.closeErr
}
