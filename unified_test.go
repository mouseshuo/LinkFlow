package main

import (
	"context"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"
)

func TestUnifiedInventory(t *testing.T) {
	host, engine := testApp(t, "Desk"), testApp(t, "Engine")
	engine.legacy = &classicClient{localID: "pc", host: "pc", address: "127.0.0.1:17890"}
	d := &desktopSystem{group: host, engine: engine, unlock: func() {}}
	host.desktop = d
	host.cfg.Listen = freeAddress(t)
	laptop, phone := randText(16), randText(16)
	host.cfg.Members = map[string]member{
		laptop: {Identity: identity{laptop, "Laptop", "Windows"}},
		phone:  {Identity: identity{phone, "Laptop", "Android"}},
	}
	opts := desktopBinding{GroupHost: host.cfg.Local.ID, Host: "pc", Local: "pc",
		GroupMembers: map[string]string{"desk": laptop}, Names: map[string]string{"desk": "Laptop"}}
	if err := d.enableGroup(opts); err != nil {
		t.Fatal(err)
	}
	defer d.close()
	sys := snapshot{Mode: "pool", Target: "pc", HostID: "pc", Online: true, Adaptive: true, Extra: []string{"local.exe"}}
	for _, id := range []string{"pc", "desk", "mac", "router", "pad"} {
		sys.Devices = append(sys.Devices, device{identity: identity{id, id, "Windows"}, Online: true, Share: true, Ready: id != "pad", Active: id == "pc"})
		sys.Lanes = append(sys.Lanes, laneView{ID: id, Owner: id, Available: true})
	}
	engine.parentStatus = sys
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
	attempt := func(good bool) int {
		c, s := net.Pipe()
		defer c.Close()
		go func() { defer s.Close(); d.serveExit(s) }()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		var nonce [64]byte
		rand.Read(nonce[:32])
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
	ok(t, guest, command{Op: "share", Share: false})
	eventually(t, func() bool { return len(a.state().Lanes) == 0 })
	if attempt(true) != 0 || len(a.state().Devices) != 2 {
		t.Fatal("revoked exit accepted or member lost")
	}
}
