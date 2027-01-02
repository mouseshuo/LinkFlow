package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// Only the local API dispatches these operations. A member's local API
// has no host binding and can only read its own controller's observations.
func (a *controller) traceAction(ctx context.Context, op string) (traceReport, error) {
	t := a.traces
	t.control.Lock()
	defer t.control.Unlock()
	if op == "trace-start" {
		if t.current() != nil {
			return traceReport{}, errors.New("本机连接诊断已开启")
		}
		view := a.state()
		s := newTrace(view.Lanes)
		s.nativeState = "unsupported"
		// An old service ignores the optional request. Do not change the
		// lease, the routing path or the peer protocol in that case.
		if a.unifiedHost() {
			s.startNative(ctx, view.Lanes, a.desktop.nativeTrace)
		}
		t.install(s)
		r := s.report()
		r.Native = s.native
		r.NativeState, r.NativeError = s.nativeState, s.nativeError
		r.LaneOrder = s.laneOrder(view)
		return r, nil
	}
	s := t.session.Load()
	if s == nil || !time.Now().Before(s.expires) {
		return traceReport{}, errors.New("没有可读的连接诊断，请先执行 trace-start")
	}
	if op == "trace-stop" {
		s.stop()
	}
	native, available := s.readNative(ctx, a.desktop.nativeTrace)
	r := s.report()
	r.NativeState, r.NativeError = s.nativeState, s.nativeError
	r.LaneOrder = s.laneOrder(a.state())
	if available {
		r.Native = true
		r.Dropped += native.Dropped
		r.Rows = append(r.Rows, native.Rows...)
		linkExits(r.Rows)
	}
	return r, nil
}

type traceRPC func(context.Context, *traceSession, string) (traceReport, string)

// Native aliases are one-based indices into the system prefix of the
// dashboard. Do not let shared aliases occupy them during a startup gap.
func (s *traceSession) startNative(ctx context.Context, lanes []laneView, call traceRPC) {
	for i, l := range lanes {
		if !strings.HasPrefix(l.ID, "system-") {
			continue
		}
		if i != s.nativeLanes {
			s.nativeState, s.nativeError = "unavailable", "lane-order"
			return
		}
		s.nativeLanes++
	}
	if s.nativeLanes == 0 {
		s.nativeState, s.nativeError = "unavailable", "no-lanes"
		return
	}
	r, failure := call(ctx, s, "start")
	if failure == "unavailable" {
		s.nativeState, s.nativeError = "unavailable", "start-unavailable"
		return
	}
	if failure == "" && r.Active && !r.SessionMissing && r.NativeLanes == s.nativeLanes {
		s.native, s.nativeState = true, "active"
		return
	}
	// A lost reply does not prove that capture was never started. The
	// transport supplies its own time limit even after the client leaves.
	s.nativeState, s.nativeError = "unknown", "start-unconfirmed"
	if failure == "" {
		s.nativeError = "lane-mismatch"
	}
	if stopped, why := call(context.WithoutCancel(ctx), s, "stop"); why == "" && !stopped.Active {
		s.nativeState = "stopped"
	}
}

func (s *traceSession) readNative(ctx context.Context, call traceRPC) (traceReport, bool) {
	if !s.native && (s.nativeState != "unknown" || !s.stopped.Load()) {
		return traceReport{}, false
	}
	action := "read"
	if s.stopped.Load() || !s.native {
		action = "stop"
	}
	r, failure := call(ctx, s, action)
	if failure != "" || action == "stop" && r.Active {
		s.nativeState, s.nativeError = "unknown", action+"-unconfirmed"
		return traceReport{}, false
	}
	s.nativeState, s.nativeError = "stopped", ""
	if r.Active {
		s.nativeState = "active"
	}
	if r.SessionMissing {
		s.nativeError = "session-missing"
		return traceReport{}, false
	}
	if !s.native || r.NativeLanes != s.nativeLanes {
		s.nativeError = "no-attribution"
		return traceReport{}, false
	}
	return r, true
}

// Never use proximity, target name, or byte totals to guess a route.
// ID is shared by a traced local HTTP request and its native connection.
// A shared attempt has its own challenge-derived Bridge, even on fallback.
func linkExits(rows []traceRow) {
	shared := map[string]string{}
	native := map[string]string{}
	for i := range rows {
		r := &rows[i]
		if r.Kind == "shared" {
			shared[r.ID] = r.Lane
		}
	}
	for i := range rows {
		r := &rows[i]
		if r.Kind != "native" {
			continue
		}
		if lane := shared[r.Bridge]; lane != "" {
			if r.Path == "shared" {
				r.Lane = lane
			}
			for j := range r.Tries {
				if r.Tries[j].Path == "shared" {
					r.Tries[j].Lane = lane
				}
			}
		}
		native[r.ID] = r.Lane
	}
	for i := range rows {
		r := &rows[i]
		if r.Kind != "http" {
			continue
		}
		switch r.Path {
		case "native":
			if lane := native[r.ID]; lane != "" {
				r.Lane = lane
			}
		case "system-fallback":
			// The matching attempt did not hand a socket to HTTP. The
			// replacement connection has no verified native attribution.
			r.TriedLane, r.Lane = native[r.ID], "unknown"
		}
	}
}

func (d *desktopSystem) nativeTrace(ctx context.Context, s *traceSession, action string) (traceReport, string) {
	var r traceReport
	if d == nil || d.engine == nil || d.engine.legacy == nil || d.pool == nil || !d.pool.ready(false) {
		return r, "unavailable"
	}
	host, _, _ := net.SplitHostPort(d.engine.legacy.address)
	if host != "127.0.0.1" {
		return r, "unavailable"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := d.poolSocket(ctx, strings.Join([]string{"group-trace", d.pool.secret, s.id, action}, "|"))
	if err != nil {
		return r, "transport"
	}
	defer c.Close()
	// Missing state must never be interpreted as a confirmed stop.
	reply := struct {
		*traceReport
		Active *bool
	}{traceReport: &r}
	err = json.NewDecoder(io.LimitReader(c, 4<<20)).Decode(&reply)
	if err != nil || reply.Active == nil || r.Session != s.id || len(r.Rows) > traceLimit || r.Dropped < 0 {
		return traceReport{}, "reply"
	}
	r.Active = *reply.Active
	return r, ""
}
