package main

import (
	"net"
	"net/netip"
	"testing"
)

// Exercise actual TLS pairing on a private interface when available.
// No multicast or proxy, and a single OS-assigned port on this machine.
func TestSecondaryInvite(t *testing.T) {
	var addr string
	for _, card := range localIPv4() {
		ip, err := netip.ParseAddr(card.Address)
		if err != nil || !ip.IsPrivate() || !card.scope.Subnet.Contains(ip) {
			continue
		}
		l, err := net.Listen("tcp4", net.JoinHostPort(card.Address, "0"))
		if err == nil {
			addr = l.Addr().String()
			l.Close()
			break
		}
	}
	if addr == "" {
		t.Skip("no private interface")
	}
	host, guest := testApp(t, "Host"), testApp(t, "Phone")
	primary := freeAddress(t)
	ok(t, host, command{Op: "invite", Address: primary})
	cmd := command{Op: "invite", Address: addr, LocalNetwork: true}
	ok(t, host, cmd)
	ok(t, host, command{Op: "cancel-invite"})
	host.mu.Lock()
	closed := host.lan == nil
	host.mu.Unlock()
	if !closed {
		t.Fatal("unused listener remained active")
	}
	code := ok(t, host, cmd)
	if _, err := guest.queryCertificate(primary); err == nil {
		t.Fatal("wrong endpoint accepted LAN invite")
	}
	ok(t, guest, command{Op: "join", Invite: code})
	if host.state().Listen != primary || guest.cfg.Parent.Address != addr {
		t.Fatal("primary changed or registration lost")
	}
	host.close()
	cfg, err := readConfig(host.dir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	next := newController(host.dir, cfg)
	defer next.close()
	runTestApp(t, next)
	guestID := guest.cfg.Local.ID
	runTestApp(t, guest)
	eventually(t, func() bool { return guest.state().Online })
	ok(t, next, command{Op: "forget", ID: guestID})
	next.mu.Lock()
	defer next.mu.Unlock()
	if next.lan != nil || next.hub == nil {
		t.Fatal("wrong listener retained after removal")
	}
}
