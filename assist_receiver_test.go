package main

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/assist"
)

func TestAssistReceiverOwnTurnMatchesEnabledProviders(t *testing.T) {
	a := assistTestHost(t)
	id := a.cfg.Local.ID
	a.cfg.Share = true
	a.parentStatus = snapshot{Unified: true, Online: true, Mode: "pool", Target: id,
		Devices: []device{{identity: a.cfg.Local, Active: true, Online: true, Share: true}},
		Assist:  &assistView{Mode: "manual", Available: true, Hold: true}, Lanes: []laneView{{ID: id, Owner: id, Available: true}}}
	s := &a.parentStatus
	for _, helper := range []string{"a", "b", "c", "d", "e"} {
		s.Lanes = append(s.Lanes, laneView{ID: "system-" + helper, Owner: helper, Available: true})
	}
	count := func(n int) int {
		t.Helper()
		own := 0
		for range n {
			valid, self := a.receiverTurnLocked()
			if !valid {
				t.Fatal("lost local exit")
			}
			if self {
				own++
			}
		}
		return own
	}
	if got := count(12); got != 2 {
		t.Fatalf("six available paths: %d", got)
	}
	s.Assist.Mode = "auto"
	s.Assist.Helpers = []string{"a", "b", "c"}
	if got := count(12); got != 3 {
		t.Fatalf("three eligible donors: %d", got)
	}
	s.Assist.Helpers = nil
	if got := count(5); got != 5 {
		t.Fatalf("no donors: %d", got)
	}
	a.cfg.Share = false
	if valid, _ := a.receiverTurnLocked(); valid {
		t.Fatal("share opt-out ignored")
	}
	a.cfg.Share = true
	s.Assist = nil
	if valid, _ := a.receiverTurnLocked(); valid {
		t.Fatal("old server must keep legacy behavior")
	}
}

func TestAssistMappedMemberKeepsSystemDownload(t *testing.T) {
	for _, mode := range []string{"manual", "auto"} {
		t.Run(mode, func(t *testing.T) {
			host := assistTestHost(t)
			client := assistTestHost(t)
			id := client.cfg.Local.ID
			_, session := assistTestPeer(t, host, id, true, true, false)
			client.cfg.Parent = &registration{ID: host.cfg.Local.ID}
			client.parent = &peer{session: session}
			client.parentSeen = time.Now()
			client.applied = false
			client.parentStatus = snapshot{Unified: true, Online: true, Mode: "pool", Target: id, HostID: host.cfg.Local.ID,
				Devices: []device{{identity: client.cfg.Local, Active: true, Online: true, Ready: true, SystemDevice: true}},
				Assist:  &assistView{Mode: mode, Available: true, Hold: true}, Lanes: []laneView{{ID: "system-laptop", Owner: id, Available: true}}}
			defer func() { client.parent = nil; client.cfg.Parent = nil }()
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("USERPROFILE", dir)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "member-file") }))
			defer origin.Close()
			client.dial = func(ctx context.Context, addr, source string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", origin.Listener.Addr().String())
			}
			q := downloadRequest{Name: "member.bin", Workers: 1, URL: "http://payload.invalid/member.bin"}
			if !canDownload(client.state()) {
				t.Fatal("mapped member did not confirm its system route")
			}
			if err := client.requestDownload(q); err != nil {
				t.Fatal(err)
			}
			waitDownload(t, client.download.done)
			data, err := os.ReadFile(filepath.Join(dir, "Downloads", "LinkFlow", q.Name))
			if err != nil || string(data) != "member-file" || host.openFlows.Load() != 0 {
				t.Fatalf("mapped file: %v", err)
			}
			// The same dashboard on a portable endpoint must retain the guard.
			client.parentStatus.Devices[0].SystemDevice = false
			client.applied, client.memberWant = true, true
			q.Name = "refused.bin"
			if !canDownload(client.state()) {
				t.Fatal("portable fixture not ready")
			}
			if err := client.requestDownload(q); !errors.Is(err, errAssistBusy) {
				t.Fatalf("bypassed rejected registration: %v", err)
			}
			if client.download.view().Running {
				t.Fatal("rejected job started")
			}
		})
	}
}
func TestAssistReceiverOwnPathUsesLocalSocketExactlyOnce(t *testing.T) {
	a := assistTestHost(t)
	id := a.cfg.Local.ID
	client, remote := net.Pipe()
	defer remote.Close()
	dials := 0
	a.dial = func(context.Context, string, string) (net.Conn, error) { dials++; return client, nil }
	a.cfg.Share = true
	host := assistTestHost(t)
	remotePeer, session := assistTestPeer(t, host, id, true, true, false)
	host.applied = false
	host.target = id
	remotePeer.active, remotePeer.lease = true, true
	a.cfg.Parent = &registration{ID: host.cfg.Local.ID}
	a.parent = &peer{session: session}
	a.parentSeen = time.Now()
	a.memberWant = true
	a.parentStatus = snapshot{Unified: true, Online: true, Mode: "pool", Target: id,
		Devices: []device{{identity: a.cfg.Local, Active: true, Online: true, Share: true}},
		Assist:  &assistView{Mode: "auto", Available: true, Hold: true}, Lanes: []laneView{{ID: id, Owner: id, Available: true}}}
	c, err := a.open(t.Context(), transferDest)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if assignedLane(c) != id || dials != 1 || host.openFlows.Load() != 1 {
		t.Fatal("own path loop or missing label")
	}
	go func() { _, _ = remote.Write([]byte("trace")) }()
	var buf [5]byte
	if _, err = io.ReadFull(c, buf[:]); err != nil {
		t.Fatal(err)
	}
	if r := a.receiverReportLocked(); r == nil || r.Active != 1 || r.Rx != 5 || a.forwarded.Load() != 0 {
		t.Fatalf("bad owner accounting: %+v", r)
	}
	c.Close()
	eventually(t, func() bool { return host.openFlows.Load() == 0 })
	if r := a.receiverReportLocked(); r.Active != 0 || r.Rx != 5 || a.load.Active.Load() != 0 {
		t.Fatal("local exit accounting on close")
	}
	a.parent = nil
	a.cfg.Parent = nil
}
func TestAssistReceiverDoesNotReenterLendingPool(t *testing.T) {
	a, _ := unifiedTestHost(t)
	id := randText(16)
	p, _ := assistTestPeer(t, a, id, true, true, false)
	a.mode, a.target = "pool", id
	p.active = true
	a.setReceiverReportLocked(p, &receiverReport{Rx: 700, Active: 2})
	s := a.state()
	if s.Target != id || s.Connections != 2 || len(s.Lanes) != 6 || s.Lanes[5].Owner != id || s.Lanes[5].Rx != 700 {
		t.Fatal("missing observed client path")
	}
	if len(a.desktop.sharedLocked()) != 0 {
		t.Fatal("client offered its own tunnel to itself")
	}
	a.setReceiverReportLocked(p, &receiverReport{Active: -1})
	if p.receiver != nil {
		t.Fatal("accepted an invalid count")
	}
	p.share = false
	a.setReceiverReportLocked(p, &receiverReport{Rx: 700})
	if p.receiver != nil {
		t.Fatal("unshared receiver published a lane")
	}
}

func TestPortableReceiptRequiresActualRoute(t *testing.T) {
	p := &groupPool{}
	sys := snapshot{Lanes: []laneView{{ID: "first"}, {ID: "second"}}}
	if p.receiptLane(sys, [17]byte{2}) != "system-second" {
		t.Fatal("native order lost")
	}
	for _, input := range [][17]byte{{0}, {3}, {254}, {255}} {
		if p.receiptLane(sys, input) != "system" {
			t.Fatal("guessed a missing route")
		}
	}
	nonce := []byte("test callback")
	key := bridgeID(nonce)
	proof := [17]byte{255}
	if _, err := hex.Decode(proof[1:], []byte(key)); err != nil {
		t.Fatal(err)
	}
	done := p.registerReceipt(key, "portable")
	if p.receiptLane(sys, proof) != "portable" {
		t.Fatal("shared route lost")
	}
	mismatch := proof
	mismatch[12] ^= 1
	if p.receiptLane(sys, mismatch) != "system" {
		t.Fatal("matched a different callback")
	}
	done()
	if p.receiptLane(sys, proof) != "system" {
		t.Fatal("receipt survived callback")
	}
	first := p.registerReceipt(key, "portable")
	second := p.registerReceipt(key, "other")
	if p.receiptLane(sys, proof) != "system" {
		t.Fatal("ambiguous callback guessed")
	}
	first()
	second()
}

func TestAssistHoldSurvivesShareOptOutAndFileGaps(t *testing.T) {
	host := assistTestHost(t)
	active, session := assistTestPeer(t, host, "active", true, true, false)
	assistTestPeer(t, host, "next", true, true, false)
	assistTestPeer(t, host, "idle", true, true, false)
	host.target, host.applied = "active", false
	active.lease, active.active = true, true
	ok(t, host, command{Op: "assist", Mode: "auto"})
	h := &receiverHolds{}
	scope, cancel := context.WithCancel(t.Context())
	defer cancel()
	var releases [16]func()
	var wg sync.WaitGroup
	for i := range releases {
		wg.Go(func() {
			stop, err := h.acquire(t.Context(), scope, session, host.state().Revision)
			if err != nil {
				t.Errorf("could not reserve: %v", err)
				return
			}
			releases[i] = stop
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	for _, stop := range releases {
		defer stop()
	}
	if host.openFlows.Load() != 1 || len(host.slots) != 1 {
		t.Fatalf("expected one long-lived data reservation, have %d/%d", host.openFlows.Load(), len(host.slots))
	}
	ack, err := request(session, wire{Kind: "status", Active: true, Ready: true, Share: false, Ack: host.state().Revision})
	if err != nil || !ack.OK || !ack.Want {
		t.Fatalf("heartbeat blocked by reservation: %v", err)
	}
	traffic := map[string]assist.Load{"active": {}, "next": {Down: 80}, "idle": {}}
	assistSample(host, 0, traffic)
	assistAdvance(host, 30*time.Second, traffic)
	if s := host.state(); s.Pending != "" || s.Target != "active" || host.openFlows.Load() != 1 {
		t.Fatal("share change lost the direct hold")
	}
	for _, stop := range releases[1:] {
		stop()
		stop()
	}
	assistAdvance(host, 30*time.Second, traffic)
	if s := host.state(); s.Pending != "" || s.Target != "active" || host.openFlows.Load() != 1 {
		t.Fatal("last file owner not protected across ranges")
	}
	releases[0]()
	eventually(t, func() bool { return host.openFlows.Load() == 0 && len(host.slots) == 0 })
	assistSample(host, 0, traffic)
	assistAdvance(host, quietBeforeChange, traffic)
	assistAdvance(host, assist.ConfirmFor, traffic)
	if s := host.state(); s.Pending != "next" {
		t.Fatalf("did not release after last direct flow closed: %+v", s.Assist)
	}
}

func TestAssistHoldAndHandoffAreMutuallyExclusive(t *testing.T) {
	a := assistTestHost(t)
	p, session := assistTestPeer(t, a, "current", true, true, false)
	a.target, a.applied = "current", false
	p.lease, p.active = true, true
	ok(t, a, command{Op: "assist", Mode: "auto"})
	h := &receiverHolds{}
	if _, err := h.acquire(t.Context(), t.Context(), session, a.revision+1); err == nil {
		t.Fatal("stale revision accepted")
	}
	a.assistChanging.Store(true)
	if _, err := h.acquire(t.Context(), t.Context(), session, a.revision); err == nil {
		t.Fatal("reservation admitted during conditional commit")
	}
	a.assistChanging.Store(false)
	release, err := h.acquire(t.Context(), t.Context(), session, a.revision)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	a.assistChanging.Store(true)
	err = a.groupControl(command{Op: "select", ID: a.cfg.Local.ID, onlyIdle: true}, "")
	a.assistChanging.Store(false)
	if err != errAssistBusy || a.state().Target != "current" {
		t.Fatalf("reservation missed by final check: %v", err)
	}
	release()
	eventually(t, func() bool { return a.openFlows.Load() == 0 })
}

func TestAssistUnmeteredGatewayCanYieldWithoutLending(t *testing.T) {
	a := assistTestHost(t)
	p, _ := assistTestPeer(t, a, "gateway", true, true, false)
	assistTestPeer(t, a, "next", true, true, false)
	a.target, a.applied = "gateway", false
	p.active, p.lease = true, true
	ok(t, a, command{Op: "assist", Mode: "auto"})
	traffic := map[string]assist.Load{"gateway": {Gateway: true, IdleUnknown: true}, "next": {Down: 60}}
	a.openFlows.Add(1)
	assistSample(a, 0, traffic)
	assistAdvance(a, 30*time.Second, traffic)
	if a.pending != "" || a.target != "gateway" {
		t.Fatal("live gateway stream not protected")
	}
	a.openFlows.Add(-1)
	assistSample(a, 0, traffic)
	assistAdvance(a, quietBeforeChange, traffic)
	assistAdvance(a, assist.ConfirmFor, traffic)
	if a.pending != "next" || a.canHelpLocked("gateway", "next", time.Now()) {
		t.Fatalf("unexpected unmetered-gateway policy: %+v", a.state().Assist)
	}
}
