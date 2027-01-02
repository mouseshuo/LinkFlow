package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"
)

func unifiedTestHost(t *testing.T) (*controller, string) {
	t.Helper()
	host, engine := testApp(t, "Desk"), testApp(t, "Engine")
	engine.legacy = &classicClient{localID: "pc", host: "pc", address: "127.0.0.1:17890"}
	d := &desktopSystem{group: host, engine: engine, unlock: func() {}}
	host.desktop = d
	host.cfg.Listen = freeAddress(t)
	laptop := randText(16)
	host.cfg.Members = map[string]member{
		laptop: {Identity: identity{laptop, "Laptop", "Windows"}},
	}
	opts := desktopBinding{GroupHost: host.cfg.Local.ID, Host: "pc", Local: "pc",
		GroupMembers: map[string]string{"desk": laptop}, Names: map[string]string{"desk": "Laptop"}}
	if err := d.enableGroup(opts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	sys := snapshot{Mode: "pool", Target: "pc", HostID: "pc", Online: true, Adaptive: true, Extra: []string{"local.exe"}}
	for _, id := range []string{"pc", "desk", "mac", "router", "pad"} {
		sys.Devices = append(sys.Devices, device{identity: identity{id, id, "Windows"}, Online: true, Share: true, Ready: id != "pad", Active: id == "pc"})
		sys.Lanes = append(sys.Lanes, laneView{ID: id, Owner: id, Available: true})
	}
	engine.parentStatus = sys
	return host, laptop
}

func TestUnifiedInventory(t *testing.T) {
	host, laptop := unifiedTestHost(t)
	d := host.desktop
	engine := d.engine
	sys := engine.parentStatus
	phone := randText(16)
	host.cfg.Members[phone] = member{Identity: identity{phone, "Laptop", "Android"}}
	for i := 0; i < 3; i++ {
		s := host.state()
		if !s.Unified || !s.Enabled || len(s.Devices) != 6 || len(s.Lanes) != 5 || s.Target != host.cfg.Local.ID || s.Devices[1].ID != laptop || s.Devices[5].ID != phone || s.Devices[5].Online || s.Devices[5].Share || s.Devices[4].Ready || len(s.Linked) != 1 {
			t.Fatalf("invalid group %+v", s.Devices)
		}
		for j, l := range s.Lanes {
			if l.Owner != s.Devices[j].ID {
				t.Fatal("lane owner mismatch")
			}
		}
	}
	if sys.Lanes[0].ID != "pc" || sys.Devices[0].ID != "pc" {
		t.Fatal("mutated cached inventory")
	}
	reject(t, host, command{Op: "select", ID: "system-pad"})
	if err := d.control(command{Op: "select", ID: host.cfg.Local.ID}, phone); err == nil {
		t.Fatal("unprivileged switch")
	}
	host.mode = "pool"
	host.target = phone
	if s := host.state(); s.Target != phone || s.Devices[0].Active || s.Enabled {
		t.Fatal("simultaneous targets")
	}
	host.mode = "off"
	engine.parentStatus.Target = "mac"
	if s := host.state(); s.Target != "system-mac" || s.Enabled {
		t.Fatal("wrong native target")
	}
}

func TestUnifiedMemberReconnect(t *testing.T) {
	host, laptop := unifiedTestHost(t)
	phone := testApp(t, "Phone")
	phone.cfg.Local.Platform = "Android"
	code := ok(t, host, command{Op: "invite"})
	ok(t, phone, command{Op: "join", Invite: code})
	reg, local := phone.cfg.Parent, phone.cfg.Local

	// Drive the same reconnect and status calls as watch, pausing between
	// sessions so the offline roster can be checked deterministically.
	connect := func() *peer {
		t.Helper()
		if err := phone.reconnect(reg, local); err != nil {
			t.Fatal(err)
		}
		phone.mu.Lock()
		p := phone.parent
		phone.mu.Unlock()
		if p == nil || phone.syncMember(p) {
			t.Fatal("expected a connected, unselected member")
		}
		s := phone.state()
		if !s.Online || !s.Unified || s.Share || s.Manage || len(s.Extra) != 0 || len(s.Events) != 0 {
			t.Fatal("incorrect member state or private host data exposed")
		}
		ids := []string{s.HostID, laptop, "system-mac", "system-router", "system-pad", local.ID}
		if len(s.Devices) != len(ids) || len(s.Lanes) != 5 || s.Target != s.HostID {
			t.Fatal("expected the original five exits and a sixth device")
		}
		for i, id := range ids {
			if s.Devices[i].ID != id || !s.Devices[i].Online || i < 5 && s.Lanes[i].Owner != id {
				t.Fatalf("incorrect member or lane at index %d", i)
			}
		}
		return p
	}
	connect().session.Close()
	eventually(t, func() bool {
		s := host.state()
		return !phone.state().Online && len(s.Devices) == 6 && !s.Devices[5].Online
	})
	s := phone.state()
	if !s.Unified || len(s.Devices) != 6 || len(s.Lanes) != 0 || s.Target != "" {
		t.Fatal("offline member lost the roster or retained live routing")
	}
	connect()
}

func TestUnifiedSharedExit(t *testing.T) {
	a, guest, engine := testApp(t, "Desk"), testApp(t, "Mobile"), testApp(t, "Engine")
	engine.legacy = &classicClient{host: "pc", localID: "pc"}
	engine.parentStatus = snapshot{HostID: "pc", Target: "pc", Mode: "pool", Online: true, Devices: []device{{identity: identity{"pc", "Desk", "Windows"}, Ready: true, Active: true, Online: true}}}
	runTestApp(t, guest)
	code := ok(t, a, command{Op: "invite", Address: freeAddress(t)})
	d := &desktopSystem{group: a, engine: engine, pool: &groupPool{ids: map[string]string{"pc": a.cfg.Local.ID}, secret: randText(32), refreshed: time.Now()}}
	a.desktop = d
	guest.dial = func(ctx context.Context, dest, local string) (net.Conn, error) {
		c, s := net.Pipe()
		go func() { defer s.Close(); s.Write([]byte("data")) }()
		return c, nil
	}
	ok(t, guest, command{Op: "join", Invite: code, Share: true})
	eventually(t, func() bool { return guest.state().Online && len(a.state().Lanes) == 1 })
	capture := newTrace(a.state().Lanes)
	a.traces.install(capture)
	var bridge string
	attempt := func(good bool) int {
		c, s := net.Pipe()
		defer c.Close()
		go func() { defer s.Close(); d.serveExit(s) }()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		var nonce [64]byte
		rand.Read(nonce[:32])
		bridge = bridgeID(nonce[:32])
		c.Write(nonce[:32])
		buf := make([]byte, 64)
		if _, err := io.ReadFull(c, buf); err != nil {
			t.Fatal(err)
		}
		copy(nonce[32:], buf)
		r := []byte{5, 1, 0, 1, 1, 1, 1, 1, 1, 187}
		mac := poolMAC(d.pool.secret, nonce[:], r)
		if !good {
			mac[0] ^= 1
		}
		c.Write(append(r, mac...))
		n, _ := io.ReadFull(c, make([]byte, 5))
		return n
	}
	if attempt(false) != 0 || attempt(true) != 5 {
		t.Fatal("authorization or transfer failed")
	}
	eventually(t, func() bool {
		rows := capture.report().Rows
		return len(rows) > 0 && rows[0].End != "in-flight"
	})
	rows := capture.report().Rows
	if len(rows) != 1 || rows[0].ID != bridge || rows[0].Lane != "e1" || rows[0].RX != 4 || rows[0].FirstUS < 0 || rows[0].LastUS < rows[0].FirstUS || rows[0].DialUS < 0 {
		t.Fatalf("unmatched or unauthenticated shared record: %+v", rows)
	}
	ok(t, guest, command{Op: "share", Share: false})
	eventually(t, func() bool { return len(a.state().Lanes) == 0 })
	if attempt(true) != 0 || len(a.state().Devices) != 2 {
		t.Fatal("revoked exit accepted or member lost")
	}
}

func TestSharedExitDestinationFailure(t *testing.T) {
	p := newScheduler()
	now := time.Now()
	p.clock = func() time.Time { return now }
	opts := []exit{{key: "phone", available: true}}
	for _, site := range []uint64{1, 2} {
		_, m := p.reserve(opts, nil, true, site, 0)
		if m == nil {
			t.Fatal("failed CDN suppressed a different destination")
		}
		p.outcome(m, site, 0, errExitDestination)
		if _, blocked := p.reserve(opts, nil, true, site, 0); blocked != nil {
			t.Fatal("did not back off failed destination")
		}
	}
	v := p.describe(opts, true)[0]
	if v.DNSIssue != "" || !v.Available || v.Active != 0 || v.Attempts != 2 || v.DialFailures != 2 {
		t.Fatal(v)
	}
	now = now.Add(26 * time.Second)
	_, retry := p.reserve(opts, nil, true, 1, 0)
	if retry == nil {
		t.Fatal("destination never recovered")
	}
	p.outcome(retry, 1, 0, nil)
	retry.Active.Add(-1)
}
func TestUnifiedSourceTime(t *testing.T) {
	host, _ := unifiedTestHost(t)
	data := classicDashboard{SourceTicks: 639345044697924780, Total: 64, Down: 30, Up: 3, Online: true, ModeValue: 1, Target: "pc", Connections: 9}
	host.desktop.engine.parentStatus = host.desktop.engine.legacy.dashboard(data, "pc")
	s := host.state()
	if s.SampleMS != 63934504469792 || s.DownMbps != 64 || s.UpMbps != 3 || s.Connections != 9 {
		t.Fatal("lost adapter sample")
	}
}

func TestSharedExitDomain(t *testing.T) {
	key := randText(32)
	challenge := make([]byte, 64)
	for _, name := range []string{"CDN.Example.com", "localhost", "10.1.1.1", "router.local", "test.internal", "a/b.com"} {
		req := append([]byte{5, 1, 0, 3, byte(len(name))}, name...)
		req = append(req, 1, 187)
		data := append(req, poolMAC(key, challenge, req)...)
		addr, ok := readExitAddress(bytes.NewReader(data), key, challenge)
		if ok != (name == "CDN.Example.com") || ok && addr != "cdn.example.com:443" {
			t.Fatal(name, addr, ok)
		}
		data[5] ^= 1
		if _, ok = readExitAddress(bytes.NewReader(data), key, challenge); ok {
			t.Fatal("accepted changed request")
		}
	}
}

func TestSharedNoReplyAndTotals(t *testing.T) {
	p := newScheduler()
	now := time.Now()
	p.clock = func() time.Time { return now }
	opts := []exit{{key: "phone", available: true}}
	_, m := p.reserve(opts, nil, true, 1, 0)
	p.outcome(m, 1, 0, nil)
	m.Active.Add(-1)
	p.sharedResult(m, 1, 0, 0)
	if m.noReplies != 0 {
		t.Fatal("idle preconnect")
	}
	p.sharedResult(m, 1, 457, 0)
	p.outcome(m, 1, 0, nil)
	if _, blocked := p.reserve(opts, nil, true, 1, 0); blocked != nil {
		t.Fatal("no-response destination still assigned")
	}
	v := p.describe(opts, true)[0]
	if v.NoReplies != 1 || v.DNSIssue != "" || !v.Available || v.DialFailures != 0 {
		t.Fatal(v)
	}
	_, good := p.reserve(opts, nil, true, 2, 0)
	if good == nil {
		t.Fatal("different destination blocked")
	}
	p.outcome(good, 2, 0, nil)
	var jobs transferManager
	totals := newTransferTotals(nil)
	jobs.shared.Store(totals)
	c, s := net.Pipe()
	defer s.Close()
	total := &meter{}
	total.Active.Add(1)
	stream := &sharedStream{measuredConn: &measuredConn{Conn: c, laneID: "phone", lane: m, total: total}, downloads: &jobs, name: "Mobile"}
	defer stream.Close()
	go func() { s.Write([]byte("payload")) }()
	if _, err := io.ReadFull(stream, make([]byte, 7)); err != nil {
		t.Fatal(err)
	}
	jobs.shared.Store(nil)
	totals.sharedDone = true
	totals.addShared("phone", "Mobile", 500)
	rows := totals.snapshot()
	if len(rows) != 1 || rows[0].Name != "Mobile" || rows[0].Bytes != 7 || m.In.Load() != 7 || stream.received != 7 {
		t.Fatal(rows)
	}
	now = now.Add(26 * time.Second)
	if _, retry := p.reserve(opts, nil, true, 1, 0); retry == nil {
		t.Fatal("did not retry")
	}
}
