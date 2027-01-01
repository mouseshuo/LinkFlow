package main

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
)

func TestReconnectScope(t *testing.T) {
	const old = "192.168.5.10:20804"
	home := listenScope{Interface: "wifi", Hardware: "first", Subnet: netip.MustParsePrefix("192.168.5.0/24")}
	card := func(ip string, scope listenScope) localAddress {
		return localAddress{networkCard{scope.Interface, ip, true}, scope}
	}
	next := card("192.168.5.11", home)
	if got := replacementAddress(old, home, []localAddress{next}); got != "192.168.5.11:20804" {
		t.Fatalf("unexpected replacement %q", got)
	}
	other, reused, changed := home, home, home
	other.Interface = "eth"
	reused.Hardware = "second"
	changed.Subnet = netip.MustParsePrefix("192.168.5.0/25")
	for name, cards := range map[string][]localAddress{
		"offline":           nil,
		"another interface": {card(next.Address, other)},
		"reused name":       {card(next.Address, reused)},
		"changed prefix":    {card(next.Address, changed)},
		"outside subnet":    {card("192.168.6.11", home)},
		"still assigned":    {next, card("192.168.5.10", home)},
		"ambiguous":         {next, card("192.168.5.12", home)},
		"duplicate address": {next, card(next.Address, other)},
	} {
		if got := replacementAddress(old, home, cards); got != "" {
			t.Errorf("%s: unexpected move to %q", name, got)
		}
	}
	wide := home
	wide.Subnet = netip.MustParsePrefix("192.0.0.0/8")
	if replacementAddress(old, wide, []localAddress{card(next.Address, wide)}) != "" ||
		replacementAddress(old, listenScope{}, []localAddress{next}) != "" {
		t.Fatal("expanded a broad or unknown authorization")
	}
	a := testApp(t, "Host")
	a.cfg.Listen, a.cfg.ListenScope = old, home
	if err := saveConfig(a.dir, a.cfg); err != nil {
		t.Fatal(err)
	}
	c, err := readConfig(a.dir, "", 0)
	if err != nil || c.ListenScope != home {
		t.Fatalf("lost scope after restart: %v", err)
	}
	if err = a.stopHost(); err != nil {
		t.Fatal(err)
	}
	c, err = readConfig(a.dir, "", 0)
	if err != nil || c.ListenScope != (listenScope{}) || c.Listen != "" {
		t.Fatal("stale binding after stop")
	}
}

func TestReconnectHostRebind(t *testing.T) {
	a := testApp(t, "Host")
	old := freeAddress(t)
	if err := a.listenLocked(old); err != nil {
		t.Fatal(err)
	}
	memberID := randText(16)
	a.cfg.Members[memberID] = member{ViaAccount: true}
	a.mode, a.target = "pool", memberID
	next := freeAddress(t)
	if a.listenLocked(next) == nil || a.rebindHost(next) == nil {
		t.Fatal("moved an invitation-only group")
	}
	a.cfg.Account = &accountRecord{Name: "lab"}
	a.invitation = invitation{Digest: "old"}
	first := a.hub
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for _, bad := range []string{busy.Addr().String(), "0.0.0.0:19467", "203.0.113.1:19467"} {
		if a.rebindHost(bad) == nil || a.hub != first || a.cfg.Listen != old || a.invitation.Digest != "old" {
			t.Fatal("failed rebind changed the listener")
		}
	}
	next = freeAddress(t)
	if _, err := a.ctrl(command{Op: "rebind-host", Address: next}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hub == first || a.hub.Addr().String() != next || a.cfg.Listen != next || a.invitation.Digest != "" ||
		a.target != memberID || a.mode != "pool" || len(a.cfg.Members) != 1 {
		t.Fatal("rebind lost host state")
	}
	saved, err := readConfig(a.dir, "", 0)
	if err != nil || saved.Listen != next || saved.Account == nil || len(saved.Members) != 1 {
		t.Fatal("rebind did not preserve the group on disk")
	}
	// Simulate a live listener whose original card no longer owns its IP.
	a.cfg.ListenScope = listenScope{Interface: "gone"}
	a.checkListenerLocked()
	if a.hub != nil || a.beacon != nil || a.restoreListenerLocked() == nil {
		t.Fatal("kept or reopened a stale listener")
	}
}

func TestReconnectDiscoveryConflict(t *testing.T) {
	var answers discoveryAnswers
	for i := 0; i < 64; i++ {
		answers.add("192.168.1.4:19467")
	}
	if got, err := answers.result(); err != nil || got != "192.168.1.4:19467" {
		t.Fatal("duplicate replies should agree")
	}
	answers.add("192.168.1.5:19467")
	if got, err := answers.result(); err == nil || got != "" {
		t.Fatal("selected one of two conflicting hosts")
	}
}

func TestReconnectPinnedHost(t *testing.T) {
	for _, scenario := range []string{"success", "wrong pin", "wrong identity", "revoked token", "leave", "save failure"} {
		t.Run(scenario, func(t *testing.T) {
			host, guest := testApp(t, "Host"), testApp(t, "Guest")
			id := guest.cfg.Local
			token := randText(32)
			host.cfg.Members[id.ID] = member{Identity: id, Digest: digest(token), ViaAccount: true}
			addr := freeAddress(t)
			if err := host.listenLocked(addr); err != nil {
				t.Fatal(err)
			}
			reg := &registration{ID: host.cfg.Local.ID, Account: "lab", Token: token, Address: freeAddress(t), Certificate: host.cfg.Certificate}
			dir := guest.dir
			switch scenario {
			case "wrong pin":
				reg.Certificate = guest.cfg.Certificate
			case "wrong identity":
				reg.ID = randText(16)
			case "revoked token":
				reg.Token = randText(32)
			case "save failure":
				guest.dir = filepath.Join(dir, "nonexistent")
			}
			guest.cfg.Parent, guest.cfg.Share = reg, true
			if err := saveConfig(dir, guest.cfg); err != nil {
				t.Fatal(err)
			}
			if err := guest.reconnect(reg, id); err == nil {
				t.Fatal("connected to a stale loopback address")
			}
			err := guest.rediscover(reg, id, func(_ context.Context, name string) (string, error) {
				if name != reg.Account {
					t.Fatal("wrong account for discovery")
				}
				if scenario == "leave" {
					if err := guest.leave(); err != nil {
						t.Fatal(err)
					}
				}
				return addr, nil
			})
			saved, readErr := readConfig(dir, "", 0)
			if readErr != nil {
				t.Fatal(readErr)
			}
			guest.mu.Lock()
			defer guest.mu.Unlock()
			switch scenario {
			case "success":
				if err != nil || guest.parent == nil || guest.cfg.Parent.Address != addr || saved.Parent.Address != addr ||
					saved.Parent.Token != token || saved.Parent.ID != reg.ID || !bytes.Equal(saved.Parent.Certificate, reg.Certificate) ||
					!saved.Share || guest.mode != "off" || reg.Address == addr {
					t.Fatalf("failed to commit authenticated address: %v", err)
				}
			case "leave":
				if err == nil || guest.parent != nil || guest.cfg.Parent != nil || saved.Parent != nil {
					t.Fatal("resurrected registration after leaving")
				}
			default:
				if err == nil || guest.parent != nil || guest.cfg.Parent != reg || saved.Parent.Address != reg.Address {
					t.Fatal("failed reconnect modified registration")
				}
			}
		})
	}
}
