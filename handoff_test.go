package main

import (
	"errors"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

type observedInput struct {
	busy                  atomic.Int32
	overlap               atomic.Bool
	count                 *atomic.Int32
	blockStart, blockStop chan struct{}
	fail                  atomic.Bool
}

func (i *observedInput) name() string { return "manual" }
func (i *observedInput) start() error {
	if !i.busy.CompareAndSwap(0, 1) {
		return errors.New("duplicate start")
	}
	if i.count.Add(1) != 1 {
		i.overlap.Store(true)
	}
	if i.blockStart != nil {
		<-i.blockStart
	}
	return nil
}
func (i *observedInput) renew() error { return nil }
func (i *observedInput) stop() error {
	if i.fail.Load() {
		return errors.New("unavailable")
	}
	if i.busy.Load() == 1 && i.blockStop != nil {
		<-i.blockStop
	}
	if i.busy.CompareAndSwap(1, 0) {
		i.count.Add(-1)
	}
	return nil
}
func TestRestoreRetriedAndQuitBlocked(t *testing.T) {
	a := testApp(t, "Host")
	profile := &observedInput{count: &atomic.Int32{}}
	a.network = profile
	ok(t, a, command{Op: "mode", Mode: "pool"})
	if a.state().Enabled || a.state().Devices[0].Active {
		t.Fatal("selected but not yet applied")
	}
	a.refreshInput(true)
	if !a.state().Enabled || !a.state().Devices[0].Active {
		t.Fatal("not activated")
	}
	profile.fail.Store(true)
	ok(t, a, command{Op: "mode", Mode: "off"})
	a.refreshInput(false)
	if a.state().Enabled || a.state().Issue == "" || !a.restorePending {
		t.Fatal("missed pending recovery")
	}
	if a.prepareQuit() == nil {
		t.Fatal("stopped proxy before redirector released it")
	}
	profile.fail.Store(false)
	a.refreshInput(false)
	if a.state().Issue != "" || a.restorePending || profile.busy.Load() != 0 {
		t.Fatal("did not recover")
	}
	if err := a.prepareQuit(); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkHandoff(t *testing.T) {
	host, one, two := testApp(t, "Host"), testApp(t, "One"), testApp(t, "Two")
	var count atomic.Int32
	released := make(chan struct{})
	h := &observedInput{count: &count}
	first := &observedInput{count: &count, blockStop: released}
	last := &observedInput{count: &count}
	host.network, one.network, two.network = h, first, last
	defer func() {
		select {
		case <-released:
		default:
			close(released)
		}
	}()
	for _, a := range []*controller{host, one, two} {
		runTestApp(t, a)
	}
	addr := freeAddress(t)
	for _, a := range []*controller{one, two} {
		code := ok(t, host, command{Op: "invite", Address: addr})
		ok(t, a, command{Op: "join", Invite: code})
	}
	a, b := one.state().LocalID, two.state().LocalID
	eventual := func(check func() bool) {
		eventually(t, func() bool { one.notify(); two.notify(); host.notify(); return check() })
	}
	eventual(func() bool { return ready(host.state(), a) && ready(host.state(), b) })
	ok(t, host, command{Op: "select", ID: a})
	eventual(func() bool { return one.state().Enabled })
	ok(t, host, command{Op: "select", ID: b})
	eventual(func() bool { one.mu.Lock(); defer one.mu.Unlock(); return one.changing })
	for range 5 {
		two.notify()
		one.notify()
		time.Sleep(50 * time.Millisecond)
		if host.state().Devices[0].Active || last.busy.Load() != 0 || count.Load() != 1 {
			t.Fatal("new receiver granted before cleanup")
		}
	}
	close(released)
	eventual(func() bool { return two.state().Enabled })
	ok(t, host, command{Op: "select", ID: host.state().LocalID})
	eventual(func() bool { return host.state().Enabled && !two.state().Enabled })
	if h.overlap.Load() || first.overlap.Load() || last.overlap.Load() {
		t.Fatal("receivers overlapped")
	}
	ok(t, host, command{Op: "mode", Mode: "off"})
	eventual(func() bool { return count.Load() == 0 })
}

func TestMemberKeepsReportingDuringSlowStart(t *testing.T) {
	host, member := testApp(t, "Host"), testApp(t, "Member")
	gate := make(chan struct{})
	defer func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}()
	profile := &observedInput{count: &atomic.Int32{}, blockStart: gate}
	member.network = profile
	runTestApp(t, host)
	runTestApp(t, member)
	code := ok(t, host, command{Op: "invite", Address: freeAddress(t)})
	ok(t, member, command{Op: "join", Invite: code})
	id := member.state().LocalID
	eventually(t, func() bool { return ready(host.state(), id) })
	ok(t, host, command{Op: "select", ID: id})
	eventually(t, func() bool { member.notify(); return profile.busy.Load() == 1 })
	t0 := time.Now()
	eventually(t, func() bool {
		member.notify()
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.peers[id].seen.After(t0)
	})
	if host.state().Target == id || member.state().Enabled {
		t.Fatal("premature grant")
	}
	ok(t, host, command{Op: "mode", Mode: "off"})
	eventually(t, func() bool { member.notify(); member.mu.Lock(); defer member.mu.Unlock(); return !member.memberWant })
	close(gate)
	eventually(t, func() bool { return profile.busy.Load() == 0 })
	if host.state().Mode != "off" || member.state().Enabled {
		t.Fatal("obsolete grant survived")
	}
}
func TestLeaveAndRejoin(t *testing.T) {
	host, member := testApp(t, "Host"), testApp(t, "Member")
	runTestApp(t, host)
	runTestApp(t, member)
	addr := freeAddress(t)
	pair := func() {
		ok(t, member, command{Op: "join", Invite: ok(t, host, command{Op: "invite", Address: addr})})
		eventually(t, func() bool { return member.state().Online && len(host.state().Devices) == 2 })
	}
	pair()
	oldID := member.state().LocalID
	ok(t, member, command{Op: "leave"})
	eventually(t, func() bool { return len(host.state().Devices) == 1 })
	if member.state().LocalID == oldID {
		t.Fatal("old identity retained")
	}
	pair()
	// Keep the same registered member on the host while the LAN is down.
	// Closing only the session permits an immediate automatic reconnect.
	host.mu.Lock()
	host.hub.Close()
	host.hub = nil
	host.cfg.Listen = ""
	host.mu.Unlock()
	member.mu.Lock()
	session := member.parent.session
	member.mu.Unlock()
	session.Close()
	eventually(t, func() bool { return !member.state().Online })
	ok(t, member, command{Op: "leave"})
	code := ok(t, host, command{Op: "invite", Address: addr})
	ok(t, member, command{Op: "join", Invite: code})
	eventually(t, func() bool { return member.state().Online })
}
func TestRevokeEstablishedConnection(t *testing.T) {
	a := testApp(t, "Member")
	for _, sharing := range []bool{true, false} {
		left, right := net.Pipe()
		defer right.Close()
		scope := a.forward.ctx
		if sharing {
			scope = a.sharing.ctx
		}
		leased, err := authorizeStream(scope, left)
		if err != nil {
			t.Fatal(err)
		}
		defer leased.Close()
		if sharing {
			ok(t, a, command{Op: "share", Share: false})
		} else {
			ok(t, a, command{Op: "mode", Mode: "pool"})
		}
		right.SetReadDeadline(time.Now().Add(time.Second))
		if _, e := right.Read(make([]byte, 1)); e == nil || errors.Is(e, net.ErrClosed) && scope.Err() == nil {
			t.Fatal("closed without revoking access")
		} else if ne, ok := e.(net.Error); ok && ne.Timeout() {
			t.Fatal("still authorized")
		}
	}
}
func TestGatewayWaitsForBypassBeforeUsingSharedLAN(t *testing.T) {
	host := testApp(t, "Host")
	client, server := transportSessions(t)
	defer client.Close()
	defer server.Close()
	addresses := []string{"192.168.12.8", "10.1.0.2", "10.1.0.2"}
	if !slices.Equal(validLAN(addresses), []string{"10.1.0.2", "192.168.12.8"}) {
		t.Fatal("normalization failed")
	}
	for _, bad := range []string{"127.0.0.1", "1.1.1.1", "::1", "192.168.4.1\nadd rule"} {
		if validLAN([]string{bad}) != nil {
			t.Fatal("non-LAN address passed")
		}
	}
	peerID, gwID := "sender", "receiver"
	p := &peer{share: true, seen: time.Now(), lan: validLAN(addresses), session: server}
	gw := &peer{gateway: true, seen: time.Now(), session: client}
	host.peers[peerID] = p
	host.peers[gwID] = gw
	host.mode, host.target = "pool", gwID
	check := func(expect bool) {
		t.Helper()
		opts := host.guardExitsLocked([]exit{{owner: gwID, peer: client, available: true}, {owner: peerID, peer: server, available: true}})
		if !opts[0].available || opts[1].available != expect || expect && opts[1].guard != lanKey(p.lan) {
			t.Fatal("incorrect sender protection")
		}
	}
	check(false)
	gw.skipAck = lanKey(host.gatewayListLocked())
	check(true)
	p.lan = []string{"192.168.12.9"}
	check(false)
	gw.skipAck = lanKey(host.gatewayListLocked())
	check(true)
	p.lan = nil
	gw.skipAck = lanKey(host.gatewayListLocked())
	check(false)
}
