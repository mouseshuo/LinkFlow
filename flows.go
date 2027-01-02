package main

import (
	"context"
	"errors"
	"net"
	"time"
)

// Each authorization lifetime owns its data streams, independently of the
// long-lived control connection. reset runs with controller.mu held.
type flowScope struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func (f *flowScope) reset(parent context.Context) {
	if f.cancel != nil {
		f.cancel()
	}
	f.ctx, f.cancel = context.WithCancel(parent)
}
func (a *controller) detachFlowsLocked() {
	a.forward.reset(a.ctx)
	if !a.solo {
		a.download.interrupt(errRouteChanged)
	}
}

type authorizedConn struct {
	net.Conn
	unsubscribe func() bool
}

func (c *authorizedConn) CloseWrite() error { return closeWrite(c.Conn) }
func (c *authorizedConn) Close() error {
	c.unsubscribe()
	return c.Conn.Close()
}
func authorizeStream(ctx context.Context, c net.Conn) (net.Conn, error) {
	if ctx == nil || ctx.Err() != nil {
		c.Close()
		return nil, errors.New("已结束这次共享")
	}
	stop := context.AfterFunc(ctx, func() {
		c.SetDeadline(time.Now())
		c.Close()
	})
	return &authorizedConn{c, stop}, nil
}

// Stop the local redirector before acknowledging a user-initiated quit.
// If cleanup fails, keep the control loop and proxy alive for retry.
func (a *controller) prepareQuit() error {
	a.changes.Lock()
	defer a.changes.Unlock()
	a.mu.Lock()
	a.quitting = true
	a.memberWant = false
	if a.cfg.Parent == nil && a.legacy == nil && a.mode != "off" {
		a.fallbackLocked("")
	}
	a.mu.Unlock()
	err := a.network.stop()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.applied = false
	a.restorePending = err != nil
	if err != nil {
		a.quitting = false
		a.issue = restoreMessage
		a.eventLocked("异常", a.issue)
		a.notify()
		return errors.New(restoreMessage)
	}
	return nil
}
