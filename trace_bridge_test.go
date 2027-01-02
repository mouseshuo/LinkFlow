package main

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/yamux"
)

type resetTraceConn struct{ net.Conn }

func (c resetTraceConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err == io.EOF {
		err = syscall.ECONNRESET
	}
	return n, err
}

type sessionTraceConn struct {
	net.Conn
	session *yamux.Session
}

func (c sessionTraceConn) Session() *yamux.Session { return c.session }

func TestTraceBridgeCause(t *testing.T) {
	for _, side := range []string{"idle", "downstream-read", "exit-read", "downstream-write", "exit-write", "exit-session"} {
		for _, reply := range []bool{false, true} {
			t.Run(side, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					client, left := net.Pipe()
					right, origin := net.Pipe()
					defer client.Close()
					defer origin.Close()
					s := newTrace(nil)
					x := s.begin("shared", "", "")
					x.dial(time.Now(), nil)
					lane, total := &metric{}, &meter{}
					lane.Active.Add(1)
					total.Active.Add(1)
					var session *yamux.Session
					if side == "exit-session" {
						session, _ = transportSessions(t)
						right = sessionTraceConn{right, session}
					} else {
						right = resetTraceConn{right}
					}
					stream := &sharedStream{measuredConn: &measuredConn{Conn: right, trace: x, lane: lane, total: total}, downloads: &transferManager{}}
					done := make(chan struct{})
					go func() { defer close(done); bridgeTCP(resetTraceConn{left}, stream) }()
					var b [1]byte
					if _, err := client.Write([]byte{1}); err != nil {
						t.Fatal(err)
					}
					if _, err := io.ReadFull(origin, b[:]); err != nil {
						t.Fatal(err)
					}
					if reply {
						if _, err := origin.Write([]byte{2}); err != nil {
							t.Fatal(err)
						}
						if _, err := io.ReadFull(client, b[:]); err != nil {
							t.Fatal(err)
						}
					}
					synctest.Wait()
					switch side {
					case "downstream-read":
						client.Close()
					case "exit-read":
						origin.Close()
					case "downstream-write":
						origin.Write([]byte{3})
					case "exit-write":
						client.Write([]byte{4})
					case "exit-session":
						session.Close()
					}
					<-done
					rows := s.report().Rows
					if len(rows) != 1 || lane.Active.Load() != 0 || total.Active.Load() != 0 {
						t.Fatal("reservation or record leak", rows)
					}
					r := rows[0]
					if r.Cause != side || r.NoReply != (!reply && side != "downstream-write") || r.CloseUS < r.ReadyUS || r.TotalUS < r.CloseUS {
						t.Fatal(r)
					}
					if r.End == "timeout" && side != "downstream-write" && side != "exit-write" {
						t.Fatal("cleanup became timeout", r)
					}
				})
			})
		}
	}
}

func TestTraceNativeLifecycle(t *testing.T) {
	lanes := []laneView{{ID: "system-a"}, {ID: "b"}}
	for _, tc := range []struct {
		name, startErr, stopErr, state string
		count                          int
		wantCalls                      int
	}{
		{"no-lease", "unavailable", "", "unavailable", 0, 1},
		{"lost-reply", "reply", "", "stopped", 1, 2},
		{"uncertain", "transport", "reply", "unknown", 0, 2},
		{"alias-mismatch", "", "", "stopped", 2, 2},
		{"active", "", "", "active", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTrace(lanes)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			call := func(ctx context.Context, session *traceSession, action string) (traceReport, string) {
				calls++
				if session != s || ctx.Err() != nil {
					t.Fatal("wrong session or canceled cleanup")
				}
				if action == "start" {
					cancel()
					return traceReport{Active: true, NativeLanes: tc.count}, tc.startErr
				}
				if action != "stop" {
					t.Fatal(action)
				}
				return traceReport{NativeLanes: 1}, tc.stopErr
			}
			s.startNative(ctx, lanes, call)
			if s.nativeState != tc.state || s.native != (tc.state == "active") || calls != tc.wantCalls {
				t.Fatal(s.nativeState, s.native, calls)
			}
			if s.native || s.nativeState == "unknown" {
				s.stop()
				if _, ok := s.readNative(t.Context(), func(context.Context, *traceSession, string) (traceReport, string) {
					return traceReport{}, "transport"
				}); ok || s.nativeState != "unknown" || s.nativeError != "stop-unconfirmed" {
					t.Fatal(s.nativeState, s.nativeError)
				}
				s.readNative(t.Context(), func(_ context.Context, session *traceSession, action string) (traceReport, string) {
					if action != "stop" || session != s {
						t.Fatal("missing idempotent cleanup")
					}
					return traceReport{NativeLanes: 1}, ""
				})
				if s.nativeState != "stopped" {
					t.Fatal(s.nativeState)
				}
			}
		})
	}
	for _, v := range [][]laneView{nil, {{ID: "b"}}, {{ID: "b"}, {ID: "system-a"}}} {
		s := newTrace(v)
		s.startNative(t.Context(), v, nil)
		if s.native || s.nativeState != "unavailable" {
			t.Fatal("unsafe alias prefix")
		}
	}
	var absent *desktopSystem
	if _, why := absent.nativeTrace(t.Context(), nil, "read"); why != "unavailable" {
		t.Fatal(why)
	}
	s := newTrace(lanes)
	s.native, s.nativeLanes = true, 1
	s.stop()
	if _, ok := s.readNative(t.Context(), func(context.Context, *traceSession, string) (traceReport, string) {
		return traceReport{SessionMissing: true, NativeLanes: 1}, ""
	}); ok || s.nativeState != "stopped" || s.nativeError != "session-missing" {
		t.Fatal("missing session treated as empty report")
	}
}

func TestTraceSystemScopeRejected(t *testing.T) {
	a, _ := unifiedTestHost(t)
	a.desktop.engine.traces = a.traces
	ui, err := newUI(a)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.close()
	for _, op := range []string{"trace-start", "trace", "trace-stop"} {
		var payload any = struct{}{}
		if op == "trace" {
			payload = nil
		}
		if _, e := ui.access.call("system/"+op, payload); e == nil {
			t.Fatal("unexpected system diagnostic API", op)
		}
	}
	if a.traces.current() != nil {
		t.Fatal("capture was started")
	}
}

func TestTraceRenewRecheck(t *testing.T) {
	p := &groupPool{}
	p.changes.Lock()
	var calls atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := p.ensureReady(ctx, false, func() { calls.Add(1) })
	p.mu.Lock()
	p.refreshed = time.Now()
	done := p.renewing
	p.mu.Unlock()
	p.changes.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) || done == nil {
		t.Fatal("lease wait did not honor caller", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("renewal blocked")
	}
	if calls.Load() != 0 {
		t.Fatal("renewed a fresh lease")
	}
}
