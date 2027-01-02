package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/mouseshuo/LinkFlow/internal/activity"
	"github.com/mouseshuo/LinkFlow/internal/assist"
)

const assistStep = min(assist.Fresh, assist.IdleFor, assist.ConfirmFor, quietBeforeChange) / 3

func assistTestHost(t *testing.T) *controller {
	t.Helper()
	a := testApp(t, "Host")
	a.mode, a.applied = "pool", true
	a.dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("unexpected network request")
	}
	return a
}

// Register the already-authenticated end of an in-memory control session.
// No discovery, operating system integration or polling workers run here.
func assistTestPeer(t *testing.T, a *controller, id string, share, ready, manage bool) (*peer, *yamux.Session) {
	t.Helper()
	client, server := transportSessions(t)
	who := identity{ID: id, Name: id, Platform: "Android"}
	p := &peer{id: who, session: server, seen: time.Now(), share: share, ready: ready, manage: manage}
	a.cfg.Members[id] = member{Identity: who, Manage: manage}
	a.peers[id] = p
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.serveStreams(p, false)
	}()
	t.Cleanup(func() {
		client.Close()
		<-done
	})
	return p, client
}

// Advance the election's virtual sample clock separately from the live
// in-memory tunnel. Missing entries represent old peers without usage data.
func assistSample(a *controller, elapsed time.Duration, loads map[string]assist.Load) {
	a.mu.Lock()
	now := a.localUsage.at
	if now.IsZero() {
		now = a.assist.start
	}
	now = now.Add(elapsed)
	local := loads[a.cfg.Local.ID]
	local.Web = !local.Gateway
	local.Seq = a.localUsage.load.Seq + 1
	a.localUsage = deviceReading{local, now, a.assist.gen}
	for id, p := range a.peers {
		p.seen = time.Now()
		if v, ok := loads[id]; ok {
			v.Web = !v.Gateway
			v.Seq = p.usage.load.Seq + 1
			a.receiveUsageLocked(p, &usageMessage{Generation: a.assist.gen, Load: v})
			p.usage.at = now
		} else {
			a.receiveUsageLocked(p, nil)
		}
	}
	a.mu.Unlock()
	a.advanceAssist(now)
}

func assistAdvance(a *controller, elapsed time.Duration, loads map[string]assist.Load) {
	for elapsed > assistStep {
		assistSample(a, assistStep, loads)
		elapsed -= assistStep
	}
	assistSample(a, elapsed, loads)
}

func assistExitAvailable(a *controller, id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.ContainsFunc(a.exitsLocked(false), func(e exit) bool { return e.owner == id && e.available })
}

func TestAssistControlAuthorizationAndGeneration(t *testing.T) {
	a := testApp(t, "Host")
	if v := a.state().Assist; v == nil || !v.Available || v.Mode != "manual" || v.Generation != 0 {
		t.Fatalf("unexpected initial policy: %+v", v)
	}
	auto := command{Op: "assist", Mode: "auto"}
	reject(t, a, command{Op: "assist", Mode: "arbitrary"})
	manager, link := assistTestPeer(t, a, "manager", false, true, true)
	_, guest := assistTestPeer(t, a, "guest", false, true, false)
	if r, err := request(guest, wire{Kind: "control", Cmd: &auto}); (err == nil && r.OK) || a.assist.enabled {
		t.Fatal("unprivileged member enabled automatic mode")
	}
	if r, err := request(link, wire{Kind: "control", Cmd: &auto}); err != nil || !r.OK {
		t.Fatalf("authorized control failed: %v, %s", err, r.Error)
	}
	a.refreshInput(true)
	s := a.state()
	if !s.Enabled || s.Mode != "pool" || s.Assist.Mode != "auto" || s.Assist.Generation == 0 {
		t.Fatalf("automatic mode did not enter the pool: %+v", s.Assist)
	}
	gen := s.Assist.Generation
	ok(t, a, auto)
	if a.assist.gen != gen {
		t.Fatal("idempotent enable restarted the policy")
	}
	status := wire{Kind: "status", Ready: true, Usage: &usageMessage{Generation: gen, Load: assist.Load{Seq: 2, Down: 30}}}
	r, err := request(link, status)
	if err != nil || !r.OK || r.State == nil || r.State.Assist.Generation != gen || manager.usage.session == 0 {
		t.Fatalf("usage exchange failed: %v", err)
	}
	manager.usage.at = manager.usage.at.Add(-assistStep)
	first := manager.usage
	for _, seq := range []uint64{2, 1} {
		status.Usage.Load = assist.Load{Seq: seq}
		if _, err := request(link, status); err != nil || manager.usage != first {
			t.Fatalf("duplicate or reordered heartbeat refreshed the reading: %v", err)
		}
	}
	// Revoke the persisted right while the old control session still exists.
	m := a.cfg.Members["manager"]
	m.Manage = false
	a.cfg.Members["manager"] = m
	if r, err = request(link, wire{Kind: "control", Cmd: &auto}); err != nil || r.OK {
		t.Fatalf("stale session retained management permission: %v", err)
	}
	a.assistChanging.Store(true)
	err = a.switchIdle(a.state(), "guest")
	a.assistChanging.Store(false)
	if !errors.Is(err, errAssistBusy) || a.pending != "" {
		t.Fatalf("permission not rechecked at commit: %v", err)
	}
	a.advanceAssist(time.Now())
	if a.assist.enabled || manager.usage != (deviceReading{}) {
		t.Fatal("revoked manager left the policy or readings active")
	}
	ok(t, a, auto)
	status.Usage.Load.Seq++
	if _, err := request(link, status); err != nil || manager.usage != (deviceReading{}) || a.assist.gen == gen {
		t.Fatal("new policy accepted an old generation")
	}
}

func TestAssistControlMemberOnlyReportsToMatchingPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		view    *assistView
		expired bool
		send    bool
	}{
		{"old host", nil, false, false},
		{"manual host", &assistView{Mode: "manual", Generation: 7}, false, false},
		{"different policy", &assistView{Mode: "auto", Generation: 8}, false, false},
		{"expired reading", &assistView{Mode: "auto", Generation: 7}, true, false},
		{"current policy", &assistView{Mode: "auto", Generation: 7}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t, "Member")
			client, server := transportSessions(t)
			a.cfg.Parent = &registration{ID: "host"}
			a.parent = &peer{id: identity{ID: "host"}, session: client, seen: time.Now()}
			a.parentStatus = snapshot{HostID: "host", Assist: tc.view}
			a.localUsage = deviceReading{assist.Load{Seq: 3, Down: 40}, time.Now(), 7}
			if tc.expired {
				a.localUsage.at = a.localUsage.at.Add(-assist.Fresh - time.Nanosecond)
			}
			body := make(chan wire, 1)
			go func() {
				defer close(body)
				s, err := server.AcceptStream()
				if err != nil {
					return
				}
				defer s.Close()
				q, err := readFrame(s, 12000)
				if err == nil && frame(s, wire{OK: true, State: &snapshot{HostID: "host"}}) == nil {
					body <- q
				}
			}()
			a.syncMember(a.parent)
			q, ok := <-body
			if !ok || q.Kind != "status" || (q.Usage != nil) != tc.send {
				t.Fatalf("unexpected usage on heartbeat: %+v", q.Usage)
			}
			if tc.send && (q.Usage.Generation != 7 || q.Usage.Load != a.localUsage.load) {
				t.Fatal("heartbeat did not carry the accepted aggregate")
			}
		})
	}
}

func TestAssistControlNewSessionCannotReuseOldIdleGrant(t *testing.T) {
	a := assistTestHost(t)
	p, _ := assistTestPeer(t, a, "helper", true, true, false)
	ok(t, a, command{Op: "assist", Mode: "auto"})
	a.assist.start = a.assist.start.Add(-assist.IdleFor)
	loads := map[string]assist.Load{"helper": {}}
	assistSample(a, 0, loads)
	assistAdvance(a, assist.IdleFor, loads)
	if !assistExitAvailable(a, "helper") {
		t.Fatal("established idle session should be eligible")
	}
	old := p.usage.session
	a.receiveUsageLocked(p, nil)
	a.receiveUsageLocked(p, &usageMessage{Generation: a.assist.gen, Load: assist.Load{Seq: 1}})
	if p.usage.session == old || assistExitAvailable(a, "helper") {
		t.Fatal("new session reused the old idle grant before the next election")
	}
}

func TestAssistControlOnlyCurrentIdleSharedExits(t *testing.T) {
	a := assistTestHost(t)
	tablet, _ := assistTestPeer(t, a, "tablet", true, false, false)
	assistTestPeer(t, a, "private", false, true, false)
	assistTestPeer(t, a, "busy", true, true, false)
	_, legacy := assistTestPeer(t, a, "legacy", true, true, false)
	ok(t, a, command{Op: "assist", Mode: "auto"})
	if r, err := request(legacy, wire{Kind: "status", Ready: true, Share: true}); err != nil || !r.OK || r.State == nil {
		t.Fatalf("legacy heartbeat rejected: %v", err)
	}
	a.assist.start = a.assist.start.Add(-assist.IdleFor)
	loads := map[string]assist.Load{"tablet": {}, "private": {}, "busy": {Up: 128}}
	assistSample(a, 0, loads)
	assistAdvance(a, assist.IdleFor-time.Nanosecond, loads)
	if assistExitAvailable(a, "tablet") {
		t.Fatal("idle interval not yet complete")
	}
	assistSample(a, time.Nanosecond, loads)
	v := a.state().Assist
	if !slices.Equal(v.Helpers, []string{"tablet"}) || !slices.Equal(v.Busy, []string{"busy"}) ||
		!slices.Equal(v.Unknown, []string{"legacy"}) {
		t.Fatalf("unexpected eligibility: %+v", v)
	}
	for id, allowed := range map[string]bool{a.target: true, "tablet": true, "private": false, "legacy": false, "busy": false} {
		if assistExitAvailable(a, id) != allowed {
			t.Errorf("exit %s should be available=%t", id, allowed)
		}
	}
	// Admission checks must see revocations before the next election.
	tablet.share = false
	if assistExitAvailable(a, "tablet") {
		t.Fatal("new request used a revoked exit")
	}
	tablet.share = true
	tablet.usage.load.Up = 300
	if assistExitAvailable(a, "tablet") {
		t.Fatal("new request used a newly busy exit")
	}
	tablet.usage.load.Up = 0
	tablet.usage.at = time.Now().Add(-assist.Fresh - time.Nanosecond)
	tablet.seen = time.Now()
	if assistExitAvailable(a, "tablet") {
		t.Fatal("heartbeat alone extended an expired idle reading")
	}
	ok(t, a, command{Op: "assist", Mode: "manual"})
	if a.localUsage != (deviceReading{}) || tablet.usage != (deviceReading{}) || !assistExitAvailable(a, "tablet") {
		t.Fatal("manual mode did not clear samples and restore normal sharing")
	}
}

func TestAssistControlAutomaticHandoffAndManualTakeover(t *testing.T) {
	a := assistTestHost(t)
	_, link := assistTestPeer(t, a, "receiver", false, true, false)
	assistTestPeer(t, a, "tablet", true, false, false)
	ok(t, a, command{Op: "assist", Mode: "auto"})
	a.assist.start = a.assist.start.Add(-quietBeforeChange - assist.ConfirmFor - assistStep)
	loads := map[string]assist.Load{"receiver": {Down: 80}, "tablet": {}}
	assistSample(a, 0, loads)
	assistAdvance(a, quietBeforeChange, loads)
	assistAdvance(a, assist.ConfirmFor-time.Nanosecond, loads)
	if a.pending != "" {
		t.Fatal("switched before confirmation")
	}
	assistSample(a, time.Nanosecond, loads)
	s := a.state()
	if s.Pending != "receiver" || s.Target != s.LocalID || s.Assist.Target != "receiver" || s.Assist.Phase != "switching" {
		t.Fatalf("missing proposed handoff: pending=%q target=%q %+v", s.Pending, s.Target, s.Assist)
	}
	status := func(active bool, rev uint64) wire {
		t.Helper()
		r, err := request(link, wire{Kind: "status", Ready: true, Active: active, Ack: rev})
		if err != nil || !r.OK || r.State == nil {
			t.Fatalf("receiver heartbeat: %v", err)
		}
		return r
	}
	if status(false, s.Revision).Want {
		t.Fatal("second receiver granted before first released")
	}
	a.refreshInput(true)
	if !status(false, s.Revision).Want || status(true, s.Revision-1).State.Pending != "receiver" {
		t.Fatal("missing grant or stale acknowledgment committed the handoff")
	}
	if ack := status(true, s.Revision); ack.State.Target != "receiver" || ack.State.Pending != "" {
		t.Fatal("valid acknowledgment failed to activate receiver")
	}
	assistSample(a, assistStep, loads)
	if a.assist.confirmed != "receiver" || a.assist.want != "" || !assistExitAvailable(a, s.LocalID) {
		t.Fatal("old receiver did not become an eligible idle exit")
	}
	a.localUsage.load.Up = 250
	if assistExitAvailable(a, s.LocalID) {
		t.Fatal("busy local host still offered a new exit")
	}
	reject(t, a, command{Op: "select", ID: "tablet"})
	if !a.assist.enabled {
		t.Fatal("invalid manual request disabled the active policy")
	}
	ok(t, a, command{Op: "select", ID: s.LocalID})
	if a.assist.enabled || a.target != s.LocalID || status(true, a.revision).Want {
		t.Fatal("manual selection failed to revoke automatic handoff")
	}
	status(false, a.revision)
	a.refreshInput(true)
	if s := a.state(); !s.Enabled || s.Assist.Mode != "manual" || s.Assist.Generation != 0 {
		t.Fatalf("manual receiver did not resume: %+v", s.Assist)
	}
}

func TestAssistControlProtectsInflightAndOpenConnections(t *testing.T) {
	a := assistTestHost(t)
	assistTestPeer(t, a, "receiver", false, true, false)
	client, origin := net.Pipe()
	defer origin.Close()
	entered, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	a.dial = func(context.Context, string, string) (net.Conn, error) {
		close(entered)
		<-proceed
		return client, nil
	}
	result := make(chan net.Conn, 1)
	go func() {
		c, err := a.route(a.ctx, transferDest, a.cfg.Local.ID)
		if err != nil {
			t.Errorf("simulated route: %v", err)
		}
		result <- c
	}()
	<-entered
	if a.openFlows.Load() != 1 || a.load.Active.Load() != 0 {
		t.Fatal("dial not reserved before connection establishment")
	}
	scope := a.forward.ctx
	ok(t, a, command{Op: "assist", Mode: "auto"})
	loads := map[string]assist.Load{"receiver": {Down: 150}}
	checkHeld := func(stage string) {
		t.Helper()
		assistSample(a, 0, loads)
		assistAdvance(a, quietBeforeChange+assist.ConfirmFor+2*assistStep, loads)
		if s := a.state(); s.Assist.Phase != "holding" || s.Pending != "" || scope.Err() != nil {
			t.Fatalf("interrupted %s: %+v", stage, s.Assist)
		}
	}
	checkHeld("pending dial")
	release()
	c := <-result
	if c == nil || a.load.Active.Load() != 1 {
		t.Fatal("missing active connection")
	}
	checkHeld("established connection")
	c.Close()
	c.Close()
	if a.openFlows.Load() != 0 || a.load.Active.Load() != 0 {
		t.Fatal("connection was not released exactly once")
	}
	a.download.job.Running = true
	checkHeld("file transfer")
	a.download.job.Running = false
	assistSample(a, assistStep, loads)
	assistAdvance(a, quietBeforeChange, loads)
	assistAdvance(a, assist.ConfirmFor, loads)
	if a.pending != "receiver" {
		t.Fatal("selection did not resume after transfer ended")
	}
}

func TestAssistControlCrossModeRequiresIdle(t *testing.T) {
	a := assistTestHost(t)
	a.mode = "local"
	scope := a.forward.ctx
	auto := command{Op: "assist", Mode: "auto"}
	a.download.job.Running = true
	reject(t, a, auto)
	a.download.job.Running = false
	a.openFlows.Store(1)
	reject(t, a, auto)
	a.openFlows.Store(0)
	a.load.Active.Store(1)
	reject(t, a, auto)
	a.load.Active.Store(0)
	if scope.Err() != nil || a.mode != "local" || a.assist.enabled {
		t.Fatal("failed policy request disturbed active route")
	}
	ok(t, a, auto)
	if a.mode != "pool" || !a.assist.enabled {
		t.Fatal("idle host failed to enter pool")
	}
}

func TestAssistControlUnifiedServiceCompatibility(t *testing.T) {
	a, laptop := unifiedTestHost(t)
	engine := a.desktop.engine
	sys := &engine.parentStatus
	auto := command{Op: "assist", Mode: "auto"}
	if s := a.state(); !s.Unified || s.Assist == nil || s.Assist.Available || s.Assist.Mode != "manual" {
		t.Fatal("old service advertised automatic mode")
	}
	reject(t, a, auto)
	// Selecting the already active native receiver is a local no-op.
	ok(t, a, command{Op: "select", ID: a.cfg.Local.ID})
	sys.nativeAssist = true
	if err := a.controlHost(auto, laptop); err == nil {
		t.Fatal("mapped identity granted management permission")
	}
	ok(t, a, auto)
	if s := a.state(); !s.Assist.Available || s.Assist.Mode != "auto" || s.Assist.Target != a.cfg.Local.ID {
		t.Fatalf("compatible unified host: %+v", s.Assist)
	}
	sys.nativeLoad = make(map[string]deviceReading)
	for elapsed, dt := time.Duration(0), time.Duration(0); ; {
		seq := a.localUsage.load.Seq + 1
		now := a.assist.start.Add(elapsed)
		sys.nativeLoad["desk"] = deviceReading{assist.Load{Seq: seq}, now, 11}
		sys.nativeLoad["pad"] = deviceReading{assist.Load{Seq: seq}, now, 12}
		sys.nativeLoad["router"] = deviceReading{assist.Load{Seq: seq, Gateway: true, Clients: 3, Down: 96}, now, 13}
		assistSample(a, dt, map[string]assist.Load{a.cfg.Local.ID: {Down: 20}})
		if elapsed == assist.IdleFor {
			break
		}
		dt = min(assistStep, assist.IdleFor-elapsed)
		elapsed += dt
	}
	s := a.state()
	v := s.Assist
	if !slices.Equal(v.Helpers, []string{laptop, "system-pad"}) || !slices.Equal(v.Unknown, []string{"system-mac"}) ||
		v.RouterClients == nil || *v.RouterClients != 3 || v.Target != s.LocalID || s.Pending != "" {
		t.Fatalf("unified identities or demand lost: %+v", v)
	}
	sys.nativeAssist = false
	a.advanceAssist(a.localUsage.at)
	if v = a.state().Assist; v.Available || v.Phase != "unavailable" || len(v.Helpers) != 0 || len(a.assist.until) != 0 {
		t.Fatalf("service downgrade retained automatic grants: %+v", v)
	}
	ok(t, a, command{Op: "assist", Mode: "manual"})
}

func TestAssistNativeLeaseRejectsLateActivityAndReplacedSession(t *testing.T) {
	a, id := unifiedTestHost(t)
	sys := &a.desktop.engine.parentStatus
	sys.nativeAssist = true
	ok(t, a, command{Op: "assist", Mode: "auto"})
	now := time.Now()
	a.assist.until = map[string]time.Time{id: now.Add(assist.Fresh)}
	a.assist.admitted = map[string]uint64{id: 50}
	sys.nativeLoad = map[string]deviceReading{}
	check := func(want bool, label string) {
		t.Helper()
		if got := a.desktop.nativeAllowedLocked(*sys, "desk", a.cfg.Local.ID, now); got != want {
			t.Fatalf("%s admitted=%t", label, got)
		}
	}
	check(false, "missing")
	sys.nativeLoad["desk"] = deviceReading{assist.Load{Seq: 9}, now, 50}
	check(true, "idle session")
	sys.nativeLoad["desk"] = deviceReading{assist.Load{Seq: 1}, now, 51}
	check(false, "new session")
	sys.nativeLoad["desk"] = deviceReading{assist.Load{Seq: 10, Down: 50}, now, 50}
	check(false, "new download")
	sys.nativeLoad["desk"] = deviceReading{assist.Load{Seq: 11, Up: 4}, now, 50}
	check(false, "new upload")
}

func TestAssistNativeSubtractsOnlyForwardedRateAndNeverRefreshesDuplicates(t *testing.T) {
	a := assistTestHost(t)
	ok(t, a, command{Op: "assist", Mode: "auto"})
	at := a.assist.start
	s := snapshot{Target: a.cfg.Local.ID, LocalID: a.cfg.Local.ID, Devices: []device{{identity: identity{ID: "desk"}, SystemDevice: true}},
		Lanes: []laneView{{ID: "system-lan", Owner: "desk"}}, nativeLoad: map[string]deviceReading{}}
	read := func(seq uint64, sec, units int64) assist.Device {
		now := at.Add(time.Duration(sec) * time.Second)
		s.nativeLoad["desk"] = deviceReading{assist.Load{Seq: seq, Down: 24, Up: 16}, now, 3}
		s.Lanes[0].Rx = units * assist.Unit
		return a.deviceLoadsLocked(s, now)[0]
	}
	read(1, 0, 0)
	n := read(2, 2, 20)
	if n.Load.Down != 14 || n.Load.Up != 6 {
		t.Fatalf("two-second sample over-discounted: %+v", n)
	}
	if dup := read(2, 3, 28); dup.Load != n.Load || !dup.Sampled.Equal(n.Sampled) {
		t.Fatalf("duplicate changed activity: %+v", dup)
	}
	if next := read(3, 4, 52); next.Load.Down != 8 || next.Load.Up != 0 {
		t.Fatalf("duplicate moved cumulative baseline: %+v", next)
	}
}

func TestAssistNativeActiveReceiverIsNotMarkedWaitingForHandoff(t *testing.T) {
	a := assistTestHost(t)
	id := randText(16)
	assistTestPeer(t, a, id, true, true, false)
	ok(t, a, command{Op: "assist", Mode: "auto"})
	loads := map[string]assist.Load{a.cfg.Local.ID: {Down: 80}, id: {}}
	assistSample(a, 0, loads)
	assistAdvance(a, assist.IdleFor, loads)
	if v := a.state().Assist; v.Phase != "active" || len(v.Helpers) != 1 || v.Target != a.cfg.Local.ID {
		t.Fatalf("confirmed receiver with idle help: %+v", v)
	}
}

func TestAssistControlNativeUsageVersionAndFreshness(t *testing.T) {
	var data classicDashboard
	if err := json.Unmarshal([]byte(`{"ModeValue":1,"Target":"pc","Peers":[{"Key":"desk","Ready":true,"Usage":{"Seq":3,"Session":9,"Down":45}}]}`), &data); err != nil {
		t.Fatal(err)
	}
	c := &classicClient{}
	for _, version := range []int{0, 1, 2} {
		data.AssistVersion = version
		s := c.dashboard(data, "pc")
		if version == 1 {
			if !s.nativeAssist || s.nativeLoad["desk"].session != 9 || s.nativeLoad["desk"].load.Down != 45 {
				t.Fatal("valid service usage discarded")
			}
		} else if s.nativeAssist || len(s.nativeLoad) != 0 {
			t.Fatalf("unsupported version %d admitted usage", version)
		}
	}
	now := time.Unix(1700000000, 0)
	usage := *data.Peers[0].Usage
	for _, age := range []int64{-1, assist.Fresh.Milliseconds() + 1} {
		usage.AgeMS = age
		if _, ok := usage.reading(now); ok {
			t.Fatalf("accepted invalid service sample age %d", age)
		}
	}
	usage.Session, usage.AgeMS = 0, 0
	if _, ok := usage.reading(now); ok {
		t.Fatal("service sample without a session")
	}
}

func TestAssistControlMeterExcludesForwardedTraffic(t *testing.T) {
	var m usageMeter
	now := time.Unix(1700000000, 0)
	c := activity.Counters{Epoch: 1, OK: true, RX: 400, TX: 100}
	if m.measure(now, c, 0, false).Valid() {
		t.Fatal("first observation cannot grant idle status")
	}
	forwarded := uint64(20 * assist.Unit)
	c.RX += forwarded + 3*assist.Unit
	c.TX += forwarded
	if got := m.measure(now.Add(time.Second), c, forwarded, true); got != (assist.Load{Seq: 1, Down: 3, Relay: 20, Running: true}) {
		t.Fatalf("forwarding counted as local activity: %+v", got)
	}
	c.Epoch++
	if m.measure(now.Add(2*time.Second), c, forwarded, false).Valid() {
		t.Fatal("adapter reset retained old baseline")
	}
	if m.measure(now.Add(2*time.Second+assist.Fresh+time.Nanosecond), c, forwarded, false).Valid() {
		t.Fatal("stale counter gap treated as idle")
	}
}
