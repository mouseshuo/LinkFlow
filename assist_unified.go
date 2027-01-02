package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"time"
)

func gatewayReceiver(sys snapshot) bool {
	if sys.Mode != "pool" {
		return false
	}
	return slices.ContainsFunc(sys.Devices, func(v device) bool {
		return v.Platform == "OpenWrt" && (v.ID == sys.Target || v.ID == sys.Pending)
	})
}

// Only the local authenticated adapter and the receiving gateway get the LAN
// exclusion set. Never include it in a member snapshot or a diagnostic row.
func (d *desktopSystem) gatewayVerifiedLocked(sys snapshot) bool {
	return sys.nativeAssist && sys.nativeSkip != "" && sys.nativeSkip == d.pool.gatewayKey &&
		sys.nativeSkip == lanKey(d.group.gatewayListLocked())
}

// A service refresh may arrive between the election and its next lease.
// Do not transfer an idle grant to a new login or keep it after fresh
// evidence of activity. A normalized sample applies to that sequence only.
func (d *desktopSystem) nativeAllowedLocked(sys snapshot, key, target string, now time.Time) bool {
	a := d.group
	id := d.pool.id(key)
	if !a.canHelpLocked(id, target, now) {
		return false
	}
	if id == target || id == a.cfg.Local.ID {
		return true
	}
	r := sys.nativeLoad[key]
	if p := a.peers[id]; p != nil && p.usage.fresh(now) && (!r.fresh(now) || p.usage.load.Running) {
		r = p.usage
	}
	if r.session == 0 || r.session != a.assist.admitted[id] || !r.fresh(now) || r.at.Before(a.assist.start) {
		return false
	}
	if old, ok := a.assist.previous[id]; ok && old.session == r.session {
		if old.load.Seq > r.load.Seq {
			return false
		}
		var rx int64
		for _, l := range sys.Lanes {
			if l.Owner == key && l.Rx > 0 {
				rx += l.Rx
			}
		}
		r = old.normalize(r, rx).deviceReading
	}
	return r.fresh(now) && r.load.Idle(true)
}

// leaseLocked is serialized by pool.changes and group.mu. A compatible
// service receives a short-lived bit mask in its own dashboard order. Old
// services keep the original request and never opt into automatic operation.
func (d *desktopSystem) leaseLocked(sys snapshot, count int, lend bool) (string, bool) {
	a, p := d.group, d.pool
	flag := 0
	if lend {
		flag = 1
	}
	port := p.listener.Addr().(*net.TCPAddr).Port
	target := p.id(sys.Target)
	if lend || a.pending != "" {
		target = a.target
	}
	auto := a.assist.enabled && sys.nativeAssist
	base, mask, own := 0, 0, 0
	now := time.Now()
	for i, l := range sys.Lanes {
		owner := p.id(l.Owner)
		if i >= 30 {
			continue
		}
		if target == owner && !lend && a.pending == "" {
			own |= 1 << i
		}
		if !l.Available || auto && (l.Owner == sys.Pending || !d.nativeAllowedLocked(sys, l.Owner, target, now)) {
			continue
		}
		mask |= 1 << i
		base++
	}
	if !sys.nativeAssist {
		p.gatewayKey = ""
		return fmt.Sprintf("group|%d|%s|%d|%d|%d", port, p.secret, count, max(1, base), flag), false
	}
	if !auto {
		mask = -1
	}
	var skip []string
	if auto || gatewayReceiver(sys) {
		skip = a.gatewayListLocked()
		if len(skip) > 32 {
			skip = nil
		}
	}
	p.gatewayKey = ""
	if len(skip) > 0 {
		p.gatewayKey = lanKey(skip)
	}
	p.serial++
	request := fmt.Sprintf("group-v2|%d|%s|%d|%d|%d|%d|%d|%d|%s|%s|%d", port, p.secret, count, max(1, base), flag, p.serial, mask, own, p.gatewayKey, strings.Join(skip, ","), sys.nativeRev)
	if extra := a.gatewayUsageSkipLocked(now); auto && len(extra) > 0 {
		request += "|" + strings.Join(extra, ",")
	}
	return request, auto
}

// Hold the same change lock as manual operations. A conditional service
// command checks its own revision and live admissions. A plain target command
// is never a fallback for a failed conditional select.
func (d *desktopSystem) selectIdle(prev snapshot, id string) error {
	a, p := d.group, d.pool
	p.changes.Lock()
	defer p.changes.Unlock()
	a.mu.Lock()
	s := a.snapshotLocked()
	sys := d.engine.state()
	valid := a.assist.enabled && a.assistChanging.Load() && a.mayAssistLocked(a.assist.actor) &&
		a.openFlows.Load() == 0 && !a.filesBusy() && !s.Busy && s.Pending == "" && s.Target == prev.Target &&
		s.Mode == "pool" && s.Online && s.nativeAssist && s.nativeRev == prev.nativeRev && sys.Connections == 0 && s.Connections == 0 &&
		p.assistLease && p.ready(false) && p.next.ID == ""
	native := ""
	for _, v := range sys.Devices {
		if p.id(v.ID) == id {
			if !v.Ready || !v.Online || v.Platform == "OpenWrt" && !d.gatewayVerifiedLocked(sys) {
				valid = false
			}
			native = v.ID
			break
		}
	}
	if native == "" {
		peer := a.peers[id]
		if peer == nil || !peer.ready || peer.gateway || time.Since(peer.seen) > 9*time.Second || p.mapped(id) || sys.Target != sys.HostID {
			valid = false
		}
	}
	portable := a.mode == "pool" && a.target != a.cfg.Local.ID
	a.mu.Unlock()
	if !valid || !classicID.MatchString(sys.Target) {
		return errAssistBusy
	}
	to := native
	if to == "" {
		to = sys.HostID
	}
	if !classicID.MatchString(to) {
		return errAssistBusy
	}
	ctx, cancel := context.WithTimeout(a.ctx, 2500*time.Millisecond)
	defer cancel()
	c, err := d.poolSocket(ctx, fmt.Sprintf("group-pick|%s|%d|%d|%s|%s", p.secret, p.accepted, sys.nativeRev, sys.Target, to))
	if err != nil {
		return errAssistControl
	}
	defer c.Close()
	if err := readPickReply(c); err != nil {
		return err
	}
	if native == "" {
		return a.groupControl(command{Op: "select", ID: id, onlyIdle: true}, "")
	}
	if portable {
		return a.groupControl(command{Op: "mode", Mode: "off", onlyIdle: true}, "")
	}
	return nil
}

func readPickReply(r io.Reader) error {
	var ack [3]byte
	if _, err := io.ReadFull(r, ack[:]); err != nil {
		return errAssistUnconfirmed
	}
	switch string(ack[:]) {
	case "ok\n":
		return nil
	case "no\n":
		return errAssistBusy
	default:
		return errAssistUnconfirmed
	}
}
