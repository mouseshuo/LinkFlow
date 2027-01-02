package main

import (
	"context"
	"net"
	"slices"
	"time"
)

// A portable receiver on a unified host must not send a socket up to
// the desktop only to receive the same socket back as a shared exit.
// Advertise its own measured data path separately from the lending pool.
type receiverReport struct {
	Rx, Tx, Active int64
}

func (a *controller) receiverReportLocked() *receiverReport {
	s, id := &a.parentStatus, a.cfg.Local.ID
	if !a.applied || !a.memberWant || !a.cfg.Share || a.cfg.Backend == "router" || s.ControlOnly ||
		!s.Unified || s.Assist == nil || s.Mode != "pool" || s.Target != id && s.Pending != id {
		return nil
	}
	if !slices.ContainsFunc(s.Devices, func(d device) bool { return d.ID == id && !d.SystemDevice }) {
		return nil
	}
	return &receiverReport{Rx: a.receiverLocal.In.Load(), Tx: a.receiverLocal.Out.Load(), Active: a.receiverLocal.Active.Load()}
}

func (a *controller) setReceiverReportLocked(p *peer, v *receiverReport) {
	p.receiver = nil
	if v == nil || !a.unifiedHost() || a.desktop.pool.mapped(p.id.ID) || !p.share || p.gateway ||
		a.target != p.id.ID || a.mode != "pool" || a.pending != "" || !p.active || !p.ready ||
		v.Rx < 0 || v.Tx < 0 || v.Active < 0 || v.Active > 65535 {
		return
	}
	p.receiver = &laneView{ID: p.id.ID, Owner: p.id.ID, Name: p.id.Name, Status: "接收端本机", Available: true,
		Rx: v.Rx, Tx: v.Tx, Active: v.Active, ObservedMS: time.Now().UnixMilli(), Weight: 1}
}

// The matching receiver-owned lane is the host's acknowledgment. Until
// then the old single-uplink protocol continues to work unchanged.
func (a *controller) receiverTurnLocked() (eligible, own bool) {
	s, id := &a.parentStatus, a.cfg.Local.ID
	if !a.cfg.Share || !s.Unified || s.Assist == nil || !s.Assist.Hold || s.ControlOnly || a.cfg.Backend == "router" ||
		s.Target != id || s.Pending != "" || s.Mode != "pool" || s.Busy || !s.Online {
		return false, false
	}
	n := 0
	for _, l := range s.Lanes {
		if !l.Available {
			continue
		}
		if l.Owner == id {
			eligible = eligible || l.ID == id
		} else if s.Assist.Mode == "manual" || s.Assist.Mode == "auto" && slices.Contains(s.Assist.Helpers, l.Owner) {
			n++
		}
	}
	if !eligible {
		return false, false
	}
	a.receiverTurn++
	return true, a.receiverTurn%uint64(n+1) == 0
}

func (a *controller) ownReceiverSocket(ctx, scope context.Context, p *peer, revision uint64, addr, id string) (net.Conn, error) {
	release, err := a.receiverHolds.acquire(ctx, scope, p.session, revision)
	if err != nil {
		return nil, err
	}
	c, err := a.dialExit(ctx, addr, "")
	if err != nil {
		release()
		return nil, err
	}
	a.receiverLocal.Active.Add(1)
	a.load.Active.Add(1)
	return authorizeCounted(scope, &measuredConn{Conn: c, total: a.load, lane: &a.receiverLocal, laneID: id}, release)
}
