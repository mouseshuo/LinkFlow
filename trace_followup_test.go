package main

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// ensureReady enters its select after registering the request and releasing
// p.mu. Signal that point even when the worker is queued on p.changes.
type traceLeaseWaiter struct {
	context.Context
	registered func()
}

func (c traceLeaseWaiter) Done() <-chan struct{} {
	c.registered()
	return c.Context.Done()
}

func TestTraceRenewLending(t *testing.T) {
	for _, tc := range []struct {
		name         string
		queued       bool
		first, retry string
		calls        int32
		file, member bool
	}{
		{"base-refreshed-while-queued", true, "lend", "", 1, true, true},
		{"queued-no-response", true, "", "", 1, true, false},
		{"first-grants-both", false, "lend", "", 1, true, true},
		{"late-member-needs-retry", false, "base", "lend", 2, true, true},
		{"base-only", false, "base", "base", 2, true, false},
		{"no-response", false, "", "", 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &groupPool{}
			p.changes.Lock()
			unlock := sync.OnceFunc(p.changes.Unlock)
			defer unlock()
			started, proceed := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(proceed) })
			defer resume()
			var calls atomic.Int32
			renew := func() {
				reply := tc.retry
				if calls.Add(1) == 1 {
					close(started)
					<-proceed
					reply = tc.first
				}
				if reply != "" {
					p.mu.Lock()
					p.refreshed, p.lending = time.Now(), reply == "lend"
					p.mu.Unlock()
				}
			}
			request := func(lend bool) <-chan error {
				t.Helper()
				joined := make(chan struct{})
				ctx := traceLeaseWaiter{t.Context(), sync.OnceFunc(func() { close(joined) })}
				result := make(chan error, 1)
				go func() { result <- p.ensureReady(ctx, lend, renew) }()
				select {
				case <-joined:
				case err := <-result:
					t.Fatalf("lend=%v returned before joining renewal: %v", lend, err)
				}
				return result
			}
			file := request(false)
			if tc.queued {
				// Another refresh satisfies only the file before the worker
				// gets the lock. Its recheck must include the joining member.
				p.mu.Lock()
				p.refreshed = time.Now()
				p.mu.Unlock()
			} else {
				unlock()
				select {
				case <-started:
				case err := <-file:
					t.Fatalf("file request returned without starting a renewal: %v", err)
				}
			}
			member := request(true)
			unlock()
			resume()
			fileErr, memberErr := <-file, <-member
			if (fileErr == nil) != tc.file || (memberErr == nil) != tc.member || calls.Load() != tc.calls {
				t.Fatalf("file=%v member=%v renewals=%d, want success=(%v,%v) renewals=%d",
					fileErr, memberErr, calls.Load(), tc.file, tc.member, tc.calls)
			}
		})
	}
}

func TestTraceBridgeSessionCause(t *testing.T) {
	closed, open := make(chan struct{}), make(chan struct{})
	close(closed)
	for _, side := range []string{"downstream", "exit"} {
		left, right := closed, open
		if side == "exit" {
			left, right = open, closed
		}
		for _, op := range []string{"read", "write"} {
			step := bridgeResult{side + "-" + op, io.ErrUnexpectedEOF}
			want := bridgeResult{side: side + "-session"}
			if got := step.sessionCause(left, right); got != want {
				t.Errorf("%s with same session closed: got %+v, want %+v", step.side, got, want)
			}
			if got := step.sessionCause(closed, closed); got != want {
				t.Errorf("%s with both sessions closed: got %+v, want %+v", step.side, got, want)
			}
			if got := step.sessionCause(right, left); got != step {
				t.Errorf("opposite session masked %s: %+v", step.side, got)
			}
		}
		fin := bridgeResult{side + "-half-close", io.ErrClosedPipe}
		if got := fin.sessionCause(closed, closed); got != fin {
			t.Errorf("session masked half-close: %+v", got)
		}
	}
}

type traceFailedFIN struct{ net.Conn }

func (traceFailedFIN) CloseWrite() error { return io.ErrClosedPipe }

func followupWire(conn net.Conn) *measuredConn {
	x := newTrace(nil).begin("wire", "", "")
	x.dial(time.Now(), nil)
	m := &measuredConn{Conn: conn, trace: x, lane: &metric{}, total: &meter{}}
	m.lane.Active.Add(1)
	m.total.Active.Add(1)
	return m
}

func followupRow(t *testing.T, m *measuredConn) traceRow {
	t.Helper()
	rows := m.trace.s.report().Rows
	if len(rows) != 1 || m.trace.ops.Load() != 0 || m.lane.Active.Load() != 0 || m.total.Active.Load() != 0 {
		t.Fatalf("unfinished wire: rows=%v ops=%d lane=%d total=%d",
			rows, m.trace.ops.Load(), m.lane.Active.Load(), m.total.Active.Load())
	}
	return rows[0]
}

func TestTraceBridgeHalfCloseFailure(t *testing.T) {
	for _, cause := range []string{"exit-half-close", "downstream-half-close"} {
		t.Run(cause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, left := net.Pipe()
				right, origin := net.Pipe()
				defer client.Close()
				defer origin.Close()
				m := followupWire(traceFailedFIN{right})
				done := make(chan struct{})
				go func() {
					defer close(done)
					bridgeTCP(traceFailedFIN{left}, m)
				}()
				synctest.Wait()
				// EOF on the source triggers CloseWrite on the destination.
				if cause == "exit-half-close" {
					client.Close()
				} else {
					origin.Close()
				}
				<-done
				if row := followupRow(t, m); row.Cause != cause || row.End != "error" {
					t.Fatalf("failed FIN attributed to the wrong operation: %+v", row)
				}
			})
		})
	}
}

type traceSocketClose struct{ net.Conn }

func TestTraceWireCancellationPrecedesWakeupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, remote := net.Pipe()
		defer remote.Close()
		m := followupWire(conn)
		ctx, cancel := context.WithCancel(t.Context())
		c, err := authorizeStream(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, _ = c.Read(make([]byte, 1)) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		c.Close()
		if row := followupRow(t, m); row.End != "cancel" {
			t.Fatalf("cancellation misclassified: %+v", row)
		}
	})
}

func (c traceSocketClose) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if errors.Is(err, io.ErrClosedPipe) {
		err = &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}
	}
	return n, err
}

func TestTraceWireLocalCloseDuringRead(t *testing.T) {
	for _, tc := range []struct {
		name, end string
		err       error
	}{
		{"pipe", "closed", io.ErrClosedPipe},
		{"socket", "closed", net.ErrClosed},
		{"unanswered-request", "no-reply", io.ErrClosedPipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn, peer := net.Pipe()
				defer peer.Close()
				if tc.err == net.ErrClosed {
					conn = traceSocketClose{conn}
				}
				m := followupWire(conn)
				sent := tc.end == "no-reply"
				if sent {
					go io.CopyN(io.Discard, peer, 1)
					if _, err := m.Write([]byte{1}); err != nil {
						t.Fatal(err)
					}
				}
				read := make(chan error, 1)
				go func() {
					_, err := m.Read(make([]byte, 1))
					read <- err
				}()
				synctest.Wait()
				if m.trace.ops.Load() != 2 {
					t.Fatal("read was not pending at local close")
				}
				m.Close()
				if err := <-read; !errors.Is(err, tc.err) {
					t.Fatalf("read returned %v, want %v", err, tc.err)
				}
				m.Close()
				if row := followupRow(t, m); row.End != tc.end || row.Cause != "" || row.NoReply != sent {
					t.Fatalf("local close masked the wire outcome: %+v", row)
				}
			})
		})
	}
}
