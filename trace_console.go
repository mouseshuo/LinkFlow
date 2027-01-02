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
		// An old service ignores the optional request. Do not change the
		// lease, the routing path or the peer protocol in that case.
		if a.unifiedHost() {
			r, ok := a.desktop.nativeTrace(ctx, s, "start")
			s.native = ok && r.Active
		}
		t.install(s)
		r := s.report()
		r.Native = s.native
		r.LaneOrder = s.laneOrder(view)
		return r, nil
	}
	s := t.session.Load()
	if s == nil || !time.Now().Before(s.expires) {
		return traceReport{}, errors.New("没有可读的连接诊断，请先执行 trace-start")
	}
	action := "read"
	if op == "trace-stop" {
		action = "stop"
		s.stop()
	}
	var native traceReport
	var available bool
	if s.native {
		native, available = a.desktop.nativeTrace(ctx, s, action)
	}
	r := s.report()
	r.LaneOrder = s.laneOrder(a.state())
	if available {
		r.Native = true
		r.Dropped += native.Dropped
		r.Rows = append(r.Rows, native.Rows...)
		linkExits(r.Rows)
	}
	return r, nil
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
		if r.Kind == "http" && native[r.ID] != "" {
			r.Lane = native[r.ID]
		}
	}
}

func (d *desktopSystem) nativeTrace(ctx context.Context, s *traceSession, action string) (traceReport, bool) {
	var r traceReport
	if d.pool == nil || !d.pool.ready(false) {
		return r, false
	}
	host, _, _ := net.SplitHostPort(d.engine.legacy.address)
	if host != "127.0.0.1" {
		return r, false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := d.poolSocket(ctx, strings.Join([]string{"group-trace", d.pool.secret, s.id, action}, "|"))
	if err != nil {
		return r, false
	}
	defer c.Close()
	err = json.NewDecoder(io.LimitReader(c, 4<<20)).Decode(&r)
	return r, err == nil && r.Session == s.id && len(r.Rows) <= traceLimit && r.Dropped >= 0
}
