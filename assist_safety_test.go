package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/mouseshuo/LinkFlow/internal/activity"
	"github.com/mouseshuo/LinkFlow/internal/assist"
)

func TestAssistCandidateFailureKeepsHost(t *testing.T) {
	for _, reason := range []string{"timeout", "offline", "unready", "confirmed-then-offline"} {
		t.Run(reason, func(t *testing.T) {
			a := assistTestHost(t)
			_, link := assistTestPeer(t, a, "receiver", false, true, false)
			ok(t, a, command{Op: "assist", Mode: "auto"})
			a.assist.start = time.Now().Add(-quietBeforeChange - assist.ConfirmFor)
			traffic := map[string]assist.Load{"receiver": {Down: 64}}
			assistSample(a, 0, traffic)
			assistAdvance(a, quietBeforeChange, traffic)
			assistAdvance(a, assist.ConfirmFor, traffic)
			s := a.state()
			if s.Pending != "receiver" || !a.fileHandoff() {
				t.Fatalf("no pending handoff: %+v", s.Assist)
			}
			a.refreshInput(true)
			heartbeat := func(active, ready bool) wire {
				t.Helper()
				r, err := request(link, wire{Kind: "status", Ready: ready, Active: active, Ack: a.state().Revision})
				if err != nil || !r.OK {
					t.Fatalf("heartbeat: %v", err)
				}
				return r
			}
			if !heartbeat(false, true).Want {
				t.Fatal("pending target did not receive a lease")
			}
			switch reason {
			case "timeout":
				a.mu.Lock()
				a.until = time.Now().Add(-time.Second)
				a.expireReceiverLocked(time.Now())
				a.mu.Unlock()
			case "unready":
				heartbeat(false, false)
			case "confirmed-then-offline", "offline":
				if reason == "confirmed-then-offline" {
					heartbeat(true, true)
					a.advanceAssist(time.Now())
					if a.state().Target != "receiver" || a.fileHandoff() {
						t.Fatal("unable to confirm receiver")
					}
				}
				link.Close()
				eventually(t, func() bool { s := a.state(); return s.Pending == "" && s.Target == s.HostID })
			}
			if !link.IsClosed() {
				if heartbeat(false, true).Want {
					t.Fatal("failed receiver regained its lease")
				}
				heartbeat(false, true)
			}
			a.refreshInput(true)
			a.advanceAssist(time.Now())
			s = a.state()
			if s.Mode != "pool" || s.Target != s.HostID || !s.Enabled || s.Assist.Mode != "auto" || a.fileHandoff() {
				t.Fatalf("lost host after recovery: %s/%t %+v", s.Mode, s.Enabled, s.Assist)
			}
			a.mu.Lock()
			cooldown := time.Until(a.assist.failed["receiver"])
			a.mu.Unlock()
			if (reason != "confirmed-then-offline") != (cooldown > 9*time.Minute) {
				t.Fatalf("incorrect candidate penalty: %v", cooldown)
			}
		})
	}
}

func TestAssistNativeRecoveryDistinguishesManualChange(t *testing.T) {
	for _, fallback := range []bool{true, false} {
		a, _ := unifiedTestHost(t)
		sys := &a.desktop.engine.parentStatus
		sys.nativeAssist = true
		sys.nativeRev = 12
		sys.Target = "mac"
		sys.Devices[0].Active = false
		sys.Devices[2].Active = true
		ok(t, a, command{Op: "assist", Mode: "auto"})
		sys.Target = sys.HostID
		sys.Devices[0].Active = true
		sys.Devices[2].Active = false
		sys.nativeRev++
		sys.nativeFallback = fallback
		a.advanceAssist(time.Now())
		if a.assist.enabled != fallback || fallback && a.assist.confirmed != a.cfg.Local.ID {
			t.Fatalf("wrong ownership after fallback=%t", fallback)
		}
	}
}
func TestAssistUnconfirmedNativeRequest(t *testing.T) {
	for input, want := range map[string]error{"ok\n": nil, "no\n": errAssistBusy, "": errAssistUnconfirmed, "o": errAssistUnconfirmed, "bad": errAssistUnconfirmed} {
		if got := readPickReply(strings.NewReader(input)); got != want {
			t.Fatalf("reply %q: %v", input, got)
		}
	}
	for _, applied := range []bool{true, false} {
		a, _ := unifiedTestHost(t)
		sys := &a.desktop.engine.parentStatus
		sys.nativeAssist = true
		ok(t, a, command{Op: "assist", Mode: "auto"})
		now := time.Now()
		u := &a.assist
		u.want, u.candidate, u.uncertain, u.requestedAt = "system-mac", "system-mac", true, now
		a.assistAwaiting.Store(true)
		a.advanceAssist(now.Add(time.Second))
		if !a.fileHandoff() || canDownload(a.state()) {
			t.Fatal("stale snapshot admitted a file")
		}
		a.desktop.engine.traceHost = a.desktop
		for _, ctrl := range []*controller{a, a.desktop.engine} {
			if err := ctrl.startFile(downloadRequest{Name: "guarded.bin"}, "", t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "接收设备") {
				t.Fatalf("missing file gate: %v", err)
			}
		}
		if applied {
			sys.Target = "mac"
			sys.Devices[0].Active = false
			sys.Devices[2].Active = true
		}
		a.advanceAssist(now.Add(13 * time.Second))
		if !u.enabled || a.fileHandoff() || len(u.failed) > 0 || !u.lastFailure.IsZero() || u.confirmed != a.state().Target {
			t.Fatalf("unknown result penalized a member or disabled policy: %+v", a.state().Assist)
		}
	}
}

func TestAssistTrafficCanContinueThroughHandoff(t *testing.T) {
	a := assistTestHost(t)
	client, origin := net.Pipe()
	defer origin.Close()
	a.dial = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	a.assistChanging.Store(true)
	if _, err := a.route(a.ctx, transferDest, a.cfg.Local.ID); !errors.Is(err, errAssistBusy) {
		t.Fatal("reserved a new routed connection")
	}
	c, err := a.open(a.ctx, transferDest)
	if err != nil || c != client || a.load.Active.Load() != 0 || a.openFlows.Load() != 0 {
		t.Fatalf("expected an unpooled local connection: %v", err)
	}
	c.Close()
}

func TestAssistRetryAfterProviderLeaves(t *testing.T) {
	a := assistTestHost(t)
	first, x := assistTestPeer(t, a, "a", true, true, false)
	_, y := assistTestPeer(t, a, "b", true, true, false)
	a.cfg.Adaptive = true
	a.pool.stats("default").picked = 100
	attempts := make(chan string, 3)
	rejectDial := func(id string, session *yamux.Session) {
		c, err := session.AcceptStream()
		if err != nil {
			return
		}
		defer c.Close()
		if _, err := readFrame(c, 4096); err != nil {
			return
		}
		attempts <- id
		if id == "a" {
			a.mu.Lock()
			first.share = false
			a.mu.Unlock()
		}
		frame(c, wire{Error: "transport"})
	}
	go rejectDial("a", x)
	go rejectDial("b", y)
	client, origin := net.Pipe()
	defer origin.Close()
	a.dial = func(context.Context, string, string) (net.Conn, error) { attempts <- "local"; return client, nil }
	c, err := a.route(a.ctx, transferDest, a.cfg.Local.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(attempts) != 3 || <-attempts != "a" || <-attempts != "b" || <-attempts != "local" {
		t.Fatal("remaining local exit was skipped")
	}
}

func TestAssistUsageAgeAndRelayOverhead(t *testing.T) {
	a := assistTestHost(t)
	ok(t, a, command{Op: "assist", Mode: "auto"})
	p := &peer{}
	for _, age := range []int64{-1, assist.Fresh.Milliseconds() + 1} {
		a.receiveUsageLocked(p, &usageMessage{Generation: a.assist.gen, AgeMS: age, Load: assist.Load{Seq: 1}})
		if p.usage.fresh(time.Now()) {
			t.Fatal("accepted invalid sample age")
		}
	}
	a.receiveUsageLocked(p, &usageMessage{Generation: a.assist.gen, AgeMS: 8000, Load: assist.Load{Seq: 2}})
	if !p.usage.fresh(time.Now()) || p.usage.fresh(time.Now().Add(2*time.Second)) {
		t.Fatal("sample age was extended in transit")
	}
	for _, speed := range []uint64{1000000, 5000000} {
		var m usageMeter
		now := time.Now()
		c := activity.Counters{Epoch: 5, OK: true}
		m.measure(now, c, 0, false)
		c.RX += speed * 105 / 100
		c.TX += speed * 107 / 100
		v := m.measure(now.Add(time.Second), c, speed, false)
		if !v.Idle(true) || v.Idle(false) {
			t.Fatalf("framing not isolated for %d: %+v", speed, v)
		}
		c.RX += speed*105/100 + 1000000
		c.TX += speed * 107 / 100
		v = m.measure(now.Add(2*time.Second), c, speed*2, false)
		if v.Idle(true) {
			t.Fatal("new local usage hidden by overhead")
		}
	}
}

func TestAssistTruncatedAckDoesNotRetry(t *testing.T) {
	if readPickReply(io.LimitReader(strings.NewReader("ok\n"), 2)) != errAssistUnconfirmed {
		t.Fatal("truncated confirmation was treated as a refusal")
	}
}

func TestAssistCLIUsesExistingManagementPath(t *testing.T) {
	for _, mode := range []string{"manual", "auto"} {
		v, err := cliCommand([]string{"assist", mode}, strings.NewReader(""))
		if err != nil || v.Op != "assist" || v.Mode != mode || v.Share {
			t.Fatal("unexpected policy command")
		}
	}
	for _, args := range [][]string{{"assist"}, {"assist", "auto", "on"}, {"assist", "on"}, {"assist", "off"}, {"assist", "adaptive"}} {
		if _, err := cliCommand(args, strings.NewReader("")); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestAssistBusiestDeviceWinsButCurrentHostDoesNotLend(t *testing.T) {
	a := assistTestHost(t)
	for _, id := range []string{"one", "two", "three", "small", "large"} {
		assistTestPeer(t, a, id, true, true, false)
	}
	ok(t, a, command{Op: "assist", Mode: "auto"})
	a.assist.start = time.Now().Add(-quietBeforeChange - assist.ConfirmFor)
	loads := map[string]assist.Load{a.cfg.Local.ID: {Down: 16}, "one": {}, "two": {}, "three": {}, "small": {Down: 40}, "large": {Down: 250}}
	assistSample(a, 0, loads)
	assistAdvance(a, quietBeforeChange, loads)
	assistAdvance(a, assist.ConfirmFor, loads)
	s := a.state()
	if s.Pending != "large" || len(s.Assist.Helpers) != 3 {
		t.Fatalf("wrong six-device choice: %+v", s.Assist)
	}
	if a.canHelpLocked(a.cfg.Local.ID, "large", time.Now()) || a.canHelpLocked("small", "large", time.Now()) {
		t.Fatal("other busy devices must keep their own network")
	}
}

func TestAssistDirectMemberIsNotCountedAgainByGateway(t *testing.T) {
	a := assistTestHost(t)
	_, router := assistTestPeer(t, a, "gateway", true, true, false)
	p, desktop := assistTestPeer(t, a, "desktop", false, true, false)
	p.directLAN = "172.22.41.88"
	ok(t, a, command{Op: "assist", Mode: "auto"})
	v := wire{Kind: "status", Ready: true, Usage: &usageMessage{Generation: a.assist.gen, Load: assist.Load{Seq: 1, Down: 50, Web: true}}}
	r, err := request(desktop, v)
	if err != nil || !r.OK || len(r.UsageSkip) != 0 || len(r.LAN) != 0 {
		t.Fatal("non-gateway received an exclusion set")
	}
	gateway := wire{Kind: "status", Ready: true, Gateway: true, Share: true}
	r, err = request(router, gateway)
	if err != nil || !r.OK || len(r.UsageSkip) != 1 || r.UsageSkip[0] != p.directLAN {
		t.Fatal("no activity exclusion for direct peer")
	}
	for _, addr := range r.LAN {
		if addr == p.directLAN {
			t.Fatal("observation rule escaped into forwarding policy")
		}
	}
	ok(t, a, command{Op: "assist", Mode: "manual"})
	if r, err = request(router, gateway); err != nil || len(r.UsageSkip) != 0 {
		t.Fatal("activity exclusion retained after disabling")
	}
}

func TestLocalInvitationStateStaysOnHost(t *testing.T) {
	host := testApp(t, "host")
	runTestApp(t, host)
	ui, err := newUI(host)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.close()
	api, err := readRuntime(host.dir)
	if err != nil {
		t.Fatal(err)
	}
	check := func(active bool) {
		t.Helper()
		data, err := api.call("state", nil)
		var s snapshot
		if err != nil || json.Unmarshal(data, &s) != nil || s.InvitationActive == nil || *s.InvitationActive != active || (s.InvitationUntilMS != 0) != active {
			t.Fatalf("unexpected invitation indicator, active=%t error=%v", active, err)
		}
		if raw := host.state(); raw.InvitationActive != nil || raw.InvitationUntilMS != 0 {
			t.Fatal("local-only invitation data in a group snapshot")
		}
	}
	check(false)
	ok(t, host, command{Op: "invite", Address: freeAddress(t)})
	check(true)
	ok(t, host, command{Op: "cancel-invite"})
	check(false)
}
