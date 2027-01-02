package main

import (
	"bufio"
	"crypto/tls"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/assist"
)

// Check the adapter against a pinned loopback fixture without a system
// installation, real pairing material or any network configuration changes.
func assistControlFixture(t *testing.T, d *desktopSystem, reply string) *atomic.Int32 {
	t.Helper()
	id, err := createIdentity("fixture")
	if err != nil {
		t.Fatal(err)
	}
	conf, err := id.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	client, err := clientTLS(id.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp4", "127.0.0.1:0", conf)
	if err != nil {
		t.Fatal(err)
	}
	c := d.engine.legacy
	c.address, c.tls, c.key = l.Addr().String(), client, randText(32)
	key, lease := c.key, d.pool.secret
	var calls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil {
				conn.Close()
				t.Error("fixture did not get a full command")
				return
			}
			if line != "LF3|console|"+key+"|group-pick|"+lease+"|34|17|pc|mac\n" {
				t.Error("unexpected conditional command or stale lease")
			}
			calls.Add(1)
			if reply != "" {
				_, _ = io.WriteString(conn, reply)
			}
			conn.Close()
		}
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return &calls
}
func TestAssistAdapterConfirmsEvenAfterLostReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		pending     bool
	}{
		{"accepted", "ok\n", true}, {"reply-lost", "", true}, {"explicit-refusal", "no\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := unifiedTestHost(t)
			d := a.desktop
			calls := assistControlFixture(t, d, tc.reply)
			p := d.pool
			p.accepted, p.assistLease, p.refreshed = 34, true, time.Now()
			sys := &d.engine.parentStatus
			sys.nativeAssist, sys.nativeRev = true, 17
			ok(t, a, command{Op: "assist", Mode: "auto"})
			a.assist.start = time.Now().Add(-quietBeforeChange - assist.ConfirmFor - time.Second)
			age := time.Duration(0)
			for i := 0; i <= 10; i++ {
				when := a.assist.start.Add(time.Duration(i) * 2 * time.Second)
				sys.nativeLoad = map[string]deviceReading{"mac": {assist.Load{Seq: uint64(i + 1), Web: true, Down: 60}, when, 4}}
				assistSample(a, age, nil)
				age = 2 * time.Second
			}
			if calls.Load() != 1 || a.fileHandoff() != tc.pending {
				t.Fatalf("wrong reservation state calls=%d pending=%t", calls.Load(), a.fileHandoff())
			}
			if tc.pending {
				if v := a.state().Assist; v.Target != "system-mac" || v.Phase != "switching" {
					t.Fatalf("proposed receiver lost: %+v", v)
				}
				sys.Target = "mac"
				sys.Devices[0].Active = false
				sys.Devices[2].Active = true
				sys.nativeRev++
			}
			assistSample(a, time.Second, nil)
			if a.fileHandoff() || !a.assist.enabled || calls.Load() != 1 || len(a.assist.failed) > 0 || a.state().Target != a.assist.confirmed {
				t.Fatal("confirmation caused a duplicate request, stale gate or candidate penalty")
			}
		})
	}
}
func TestAssistLeaseMaskAndGatewayAcknowledgment(t *testing.T) {
	a, laptop := unifiedTestHost(t)
	d := a.desktop
	sys := &d.engine.parentStatus
	if legacy, auto := d.leaseLocked(*sys, 1, false); auto || !strings.HasPrefix(legacy, "group|") || len(strings.Split(legacy, "|")) != 6 {
		t.Fatal("legacy lease changed")
	}
	sys.nativeAssist, sys.nativeRev = true, 5
	if current, auto := d.leaseLocked(*sys, 1, false); auto || strings.Split(current, "|")[7] != "-1" {
		t.Fatal("manual host restricted")
	}
	ok(t, a, command{Op: "assist", Mode: "auto"})
	now := time.Now()
	a.assist.until = map[string]time.Time{laptop: now.Add(assist.Fresh)}
	a.assist.admitted = map[string]uint64{laptop: 3}
	sys.nativeLoad = map[string]deviceReading{"desk": {assist.Load{Seq: 1}, now, 3}}
	extra, _ := assistTestPeer(t, a, "sender", true, false, false)
	extra.lan = []string{"172.22.41.82"}
	extra.usage = deviceReading{assist.Load{Seq: 1}, now, 90}
	a.assist.until["sender"] = now.Add(assist.Fresh)
	a.assist.admitted["sender"] = 90
	raw, auto := d.leaseLocked(*sys, 1, false)
	fields := strings.Split(raw, "|")
	if !auto || len(fields) != 12 || fields[0] != "group-v2" || fields[4] != "2" || fields[7] != "3" || fields[8] != "1" || fields[11] != "5" {
		t.Fatal("mask should allow receiver and exactly one native donor")
	}
	sys.Target = "router"
	sys.Devices[3].Platform = "OpenWrt"
	if d.gatewayVerifiedLocked(*sys) || len(d.sharedLocked()) != 0 {
		t.Fatal("unverified gateway allowed shared senders")
	}
	sys.nativeSkip = fields[9]
	if !d.gatewayVerifiedLocked(*sys) {
		t.Fatal("gateway proof rejected")
	}
	if e := d.sharedLocked(); len(e) != 1 || e[0].owner != "sender" || e[0].guard != lanKey(extra.lan) {
		t.Fatal("wrong dynamic provider or guard")
	}
	extra.lan = []string{"172.22.41.83"}
	if d.gatewayVerifiedLocked(*sys) || len(d.sharedLocked()) != 0 {
		t.Fatal("stale gateway acknowledgment reused")
	}
	if err := d.selectIdle(a.state(), "system-router"); err != errAssistBusy {
		t.Fatal("unprotected gateway accepted a conditional switch")
	}
}
func TestAssistNativeRelayEndingBetweenPolls(t *testing.T) {
	now := time.Now()
	old := relaySample{deviceReading{assist.Load{Seq: 4}, now, 9}, 0}
	v := old.normalize(deviceReading{assist.Load{Seq: 5, Down: 106, Up: 106}, now.Add(2 * time.Second), 9}, 200*assist.Unit)
	if !v.load.Idle(true) || v.load.Relay != 100 {
		t.Fatal("forwarding overhead caused churn")
	}
	next := v.normalize(deviceReading{assist.Load{Seq: 6, Down: 32, Up: 1, Web: true}, now.Add(4 * time.Second), 9}, 400*assist.Unit)
	if next.load.Idle(true) || next.load.Down < 31 {
		t.Fatal("late byte counter concealed a new download")
	}
}
