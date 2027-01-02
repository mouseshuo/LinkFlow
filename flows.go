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
	a.receiverTurn = 0
	if !a.solo {
		a.download.interrupt(errRouteChanged)
	}
}

type authorizedConn struct {
	net.Conn
	unsubscribe func() bool
	release     func()
}

func (c *authorizedConn) CloseWrite() error { return closeWrite(c.Conn) }
func (c *authorizedConn) Close() error {
	c.unsubscribe()
	err := c.Conn.Close()
	if c.release != nil {
		c.release()
	}
	return err
}
func authorizeStream(ctx context.Context, c net.Conn) (net.Conn, error) {
	return authorizeCounted(ctx, c, nil)
}
func authorizeCounted(ctx context.Context, c net.Conn, release func()) (net.Conn, error) {
	if ctx == nil || ctx.Err() != nil {
		c.Close()
		if release != nil {
			release()
		}
		return nil, errors.New("已结束这次共享")
	}
	stop := context.AfterFunc(ctx, func() {
		// A deadline is only how we wake an outstanding read. Preserve the
		// initiating cancellation before the transport reports a timeout.
		if m, ok := c.(*measuredConn); ok && m.trace != nil {
			m.trace.ended(ctx.Err())
		}
		c.SetDeadline(time.Now())
		c.Close()
		if release != nil {
			release()
		}
	})
	return &authorizedConn{Conn: c, unsubscribe: stop, release: release}, nil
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
