package assist

import (
	"slices"
	"testing"
	"time"
)

const step = min(Fresh, IdleFor, ConfirmFor, HoldFor) / 3

// All devices receive a fresh sample on each tick unless a test explicitly
// replays a prior sample. No test depends on wall time or scheduler timing.
type timeline struct {
	e       Election
	now     time.Time
	devices []Device
	target  string
	blocked bool
}

func member(id string, load Load) Device {
	load.Web = !load.Gateway
	return Device{ID: id, Online: true, Ready: true, Share: true, Session: 1, Load: load}
}

func TestOnlyConfirmedHelperCanDiscountFraming(t *testing.T) {
	for _, relay := range []uint32{31, 153} {
		s := start(member("host", Load{}), member("peer", Load{}))
		s.tick(0)
		s.advance(t, IdleFor)
		v := &s.devices[1].Load
		v.Relay = relay
		v.Down, v.Up = (relay*5+99)/100, (relay*7+99)/100
		for range 12 {
			if p := s.tick(step); !slices.Equal(p.Helpers, []string{"peer"}) || p.Next != "" {
				t.Fatalf("relay reclassified: %+v", p)
			}
		}
		v.Down += 32
		if p := s.tick(step); len(p.Helpers) != 0 || !slices.Equal(p.Busy, []string{"peer"}) {
			t.Fatalf("missed local download: %+v", p)
		}
		v.Down -= 32
		if p := s.advance(t, IdleFor); len(p.Helpers) != 0 || p.Next != "" {
			t.Fatalf("residual alone earned admission: %+v", p)
		}
	}
}

func TestPrivateTrafficIsBusyWithoutWebEvidence(t *testing.T) {
	local := member("lan", Load{Down: 1600})
	local.Load.Web = false
	s := start(member("host", Load{}), local, member("downloader", Load{Down: 10}))
	s.tick(0)
	p := s.advance(t, ConfirmFor)
	wantNext(t, p, "downloader")
	if !slices.Contains(p.Busy, "lan") || slices.Contains(p.Helpers, "lan") {
		t.Fatal("busy private transfer lent bandwidth")
	}
}

func start(devices ...Device) *timeline {
	return &timeline{now: time.Unix(1700000000, 0), devices: devices, target: "host"}
}

func (s *timeline) tick(after time.Duration) Plan {
	s.now = s.now.Add(after)
	for i := range s.devices {
		s.devices[i].Load.Seq++
		s.devices[i].Sampled = s.now
	}
	return s.e.Decide(s.now, s.devices, s.target, s.blocked)
}

func wantNext(t *testing.T, p Plan, id string) {
	t.Helper()
	if p.Next != id || (p.Phase == "switching") != (id != "") || (id != "" && slices.Contains(p.Helpers, id)) {
		t.Fatalf("want next %q, got %+v", id, p)
	}
}

// Advance to a decision boundary, requiring no switch before that instant.
func (s *timeline) advance(t *testing.T, span time.Duration) Plan {
	t.Helper()
	for span > step {
		wantNext(t, s.tick(step), "")
		span -= step
	}
	return s.tick(span)
}

func TestSixDevicesOnlyIdleHelpers(t *testing.T) {
	tablet := member("exit-only tablet", Load{})
	tablet.Ready = false
	s := start(
		member("host", Load{Down: 180}),
		member("phone", Load{Down: 1, Up: 1}),
		tablet,
		member("laptop", Load{}),
		member("backup", Load{Up: 250}),
		member("TV", Load{Down: 32}),
	)
	wantNext(t, s.tick(0), "")
	if p := s.advance(t, IdleFor-time.Nanosecond); len(p.Helpers) != 0 {
		t.Fatalf("unconfirmed helpers: %+v", p)
	}
	p := s.tick(time.Nanosecond)
	wantNext(t, p, "")
	if !slices.Equal(p.Helpers, []string{"phone", "exit-only tablet", "laptop"}) ||
		!slices.Equal(p.Busy, []string{"backup", "TV"}) || len(p.Unknown) != 0 || p.RouterClients != nil {
		t.Fatalf("wrong partition for six devices: %+v", p)
	}
	s.devices[1].Load.Up = 80
	s.devices[2].Share = false
	s.devices[3].Online = false
	p = s.tick(step)
	if len(p.Helpers) != 0 || !slices.Equal(p.Busy, []string{"phone", "backup", "TV"}) {
		t.Fatalf("busy, opted-out or disconnected helper retained: %+v", p)
	}
	s.devices[1].Load.Up = 0
	s.devices[3].Online = true
	if p = s.tick(step); len(p.Helpers) != 0 {
		t.Fatalf("renewed idle interval required: %+v", p)
	}
	if p = s.advance(t, IdleFor); !slices.Equal(p.Helpers, []string{"phone", "laptop"}) {
		t.Fatalf("idle helpers did not rejoin: %+v", p)
	}
}

func TestChooseSingleDownloadReceiver(t *testing.T) {
	tablet := member("tablet", Load{Down: 900})
	tablet.Ready = false
	offline := member("offline", Load{Down: 900})
	offline.Online = false
	for _, tc := range []struct {
		name    string
		current uint32
		others  []Device
		want    string
	}{
		{"largest of several", 16, []Device{member("A", Load{Down: 80}), member("B", Load{Down: 320}), member("C", Load{Down: 150})}, "B"},
		{"exit-only and offline", 0, []Device{tablet, offline, member("PC", Load{Down: 32})}, "PC"},
		{"upload is busy but cannot win", 0, []Device{member("backup", Load{Up: 500})}, ""},
		{"tie keeps current", 48, []Device{member("A", Load{Down: 48})}, ""},
		{"small advantage keeps current", 48, []Device{member("A", Load{Down: 50})}, ""},
		{"stable tie between challengers", 0, []Device{member("B", Load{Down: 64}), member("A", Load{Down: 64})}, "B"},
		{"duplicate identity", 0, []Device{member("A", Load{}), member("A", Load{Down: 340})}, ""},
		{"empty identity", 0, []Device{member("", Load{Down: 340})}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(append(tc.others, member("host", Load{Down: tc.current}))...)
			wantNext(t, s.tick(0), "")
			wantNext(t, s.advance(t, ConfirmFor), tc.want)
		})
	}
}

func TestWiFiDemandRequiresQualifyingClients(t *testing.T) {
	for _, tc := range []struct {
		name    string
		clients int
		flows   int
		down    uint32
		want    string
	}{
		{"metered downstream", 3, 0, 80, "router"},
		{"new connections without accounting", 1, 5, 0, "router"},
		{"one observation is insufficient", 1, 1, 0, ""},
		{"router traffic alone", 0, 0, 120, ""},
		{"no clients despite reported flows", 0, 7, 0, ""},
		{"quiet clients", 4, 0, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := member("router", Load{Gateway: true, Clients: tc.clients, NewFlows: tc.flows, Down: tc.down})
			s := start(member("host", Load{}), router)
			wantNext(t, s.tick(0), "")
			p := s.advance(t, ConfirmFor)
			wantNext(t, p, tc.want)
			if p.RouterClients == nil || *p.RouterClients != tc.clients {
				t.Fatalf("missing or wrong downstream count: %+v", p)
			}
		})
	}
}

func TestUnmeteredGatewayCannotOfferHelpOrWin(t *testing.T) {
	s := start(member("host", Load{}), member("gateway", Load{Gateway: true, IdleUnknown: true, Down: 120}), member("other", Load{}))
	s.tick(0)
	p := s.advance(t, IdleFor)
	if p.Next != "" || !slices.Equal(p.Unknown, []string{"gateway"}) || !slices.Equal(p.Helpers, []string{"other"}) || p.RouterClients != nil {
		t.Fatalf("unmetered demand leaked into policy: %+v", p)
	}
}

func TestRouterClientsOnlyCountDistinctLiveGateways(t *testing.T) {
	one := member("router-a", Load{Gateway: true, Clients: 3})
	two := member("router-b", Load{Gateway: true, Clients: 2})
	offline := member("offline", Load{Gateway: true, Clients: 25})
	offline.Online = false
	s := start(one, one, offline, two)
	p := s.tick(0)
	if p.RouterClients == nil || *p.RouterClients != 5 {
		t.Fatalf("duplicated or offline router counted: %+v", p)
	}
	s.now = s.now.Add(Fresh + time.Nanosecond)
	p = s.e.Decide(s.now, s.devices, s.target, false)
	if p.RouterClients != nil || !slices.Equal(p.Unknown, []string{one.ID, two.ID}) {
		t.Fatalf("retained stale router aggregate: %+v", p)
	}
}

func TestUnknownSamplesNeitherGiveNorReceive(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Device)
	}{
		{"legacy", func(d *Device) { d.Load = Load{} }},
		{"missing timestamp", func(d *Device) { d.Sampled = time.Time{} }},
		{"future", func(d *Device) { d.Sampled = d.Sampled.Add(time.Nanosecond) }},
		{"expired", func(d *Device) { d.Sampled = d.Sampled.Add(-Fresh - time.Nanosecond) }},
		{"invalid rate", func(d *Device) { d.Load.Down = ^uint32(0) }},
		{"forged router metrics", func(d *Device) { d.Load.Clients = 2 }},
		{"negative flows", func(d *Device) { d.Load.Gateway, d.Load.NewFlows = true, -1 }},
		{"negative clients", func(d *Device) { d.Load.Gateway, d.Load.Clients = true, -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(member("peer", Load{Down: 500}))
			d := &s.devices[0]
			for i := 1; i <= 2; i++ {
				d.Sampled, d.Load.Seq = s.now, uint64(i)
				tc.edit(d)
				p := s.e.Decide(s.now, s.devices, s.target, false)
				wantNext(t, p, "")
				if !slices.Equal(p.Unknown, []string{"peer"}) || len(p.Helpers)+len(p.Busy) != 0 || p.RouterClients != nil {
					t.Fatalf("invalid sample contributed to decision: %+v", p)
				}
				s.now = s.now.Add(max(ConfirmFor, IdleFor))
			}
		})
	}
}

func TestDuplicateSamplesCannotExtendFreshness(t *testing.T) {
	s := start(member("busy", Load{Down: 90}), member("idle", Load{}))
	wantNext(t, s.tick(0), "")
	for _, elapsed := range []time.Duration{ConfirmFor, max(Fresh, IdleFor, ConfirmFor) + time.Nanosecond} {
		now := s.now.Add(elapsed)
		for i := range s.devices {
			s.devices[i].Sampled = now // replay the same sequence, even with a newer timestamp
		}
		p := s.e.Decide(now, s.devices, s.target, false)
		wantNext(t, p, "")
		if len(p.Helpers) != 0 || (elapsed > Fresh && !slices.Equal(p.Unknown, []string{"busy", "idle"})) {
			t.Fatalf("replayed data kept alive: %+v", p)
		}
	}
}

func TestRepeatedReadCannotCompleteConfirmation(t *testing.T) {
	s := start(member("PC", Load{Down: 120}))
	wantNext(t, s.tick(0), "")
	wantNext(t, s.tick(step), "")
	// The two fresh observations cover only step. Polling the same pair
	// later must not turn this short burst into sustained demand.
	now := s.now.Add(ConfirmFor - step)
	wantNext(t, s.e.Decide(now, s.devices, s.target, false), "")
}

func TestDuplicateSequenceKeepsOriginalTaskAndRouterCount(t *testing.T) {
	s := start(member("host", Load{Running: true}), member("router", Load{Gateway: true, Clients: 2}))
	s.tick(0)
	s.devices[0].Load.Running = false
	s.devices[1].Load.Clients = 7
	p := s.e.Decide(s.now.Add(step), s.devices, s.target, false)
	if p.Phase != "holding" || p.RouterClients == nil || *p.RouterClients != 2 {
		t.Fatalf("duplicate sequence changed the accepted observations: %+v", p)
	}
}

func TestSustainedDownloadAfterIdle(t *testing.T) {
	// A prior idle interval can delay a marginal signal while it smooths,
	// but it must not permanently suppress an otherwise eligible download.
	winner := func(rate uint32, warm bool) string {
		s := start(member("PC", Load{}))
		if warm {
			s.tick(0)
		}
		s.devices[0].Load.Down = rate
		for elapsed := time.Duration(0); elapsed <= 3*ConfirmFor; elapsed += step {
			if p := s.tick(step); p.Next != "" {
				return p.Next
			}
		}
		return ""
	}
	for rate := uint32(1); rate <= 64; rate++ {
		if cold, warm := winner(rate, false), winner(rate, true); cold != warm {
			t.Errorf("sustained demand %d units: cold=%q, after idle=%q", rate, cold, warm)
		}
	}
}

func TestReconnectRestartsIdleQualification(t *testing.T) {
	s := start(member("peer", Load{}))
	s.tick(0)
	if p := s.advance(t, IdleFor); !slices.Equal(p.Helpers, []string{"peer"}) {
		t.Fatalf("missing idle helper: %+v", p)
	}
	s.devices[0].Session++
	s.devices[0].Load.Seq = 0
	if p := s.tick(step); len(p.Helpers) != 0 {
		t.Fatalf("reconnected helper inherited old idle time: %+v", p)
	}
	if p := s.advance(t, IdleFor); !slices.Equal(p.Helpers, []string{"peer"}) {
		t.Fatalf("reconnected helper did not qualify again: %+v", p)
	}
}

func TestConfirmationRequiresContinuousCurrentDemand(t *testing.T) {
	download := Load{Down: 120}
	gateway := Load{Gateway: true, Down: 120, Clients: 3}
	for _, tc := range []struct {
		name   string
		demand Load
		reset  func(*timeline)
		want   string
	}{
		{"new authenticated session", download, func(s *timeline) { s.devices[1].Session++ }, "A"},
		{"sequence restart", download, func(s *timeline) { s.devices[1].Load.Seq = 0 }, "A"},
		{"missed samples", download, func(s *timeline) { s.now = s.now.Add(Fresh) }, "A"},
		{"download stopped", download, func(s *timeline) { s.devices[1].Load.Down = 0 }, ""},
		{"upload only", download, func(s *timeline) { s.devices[1].Load.Down, s.devices[1].Load.Up = 0, 250 }, ""},
		{"router clients left", gateway, func(s *timeline) { s.devices[1].Load.Clients = 0 }, ""},
		{"different leader", download, func(s *timeline) { s.devices[2].Load.Down = 900 }, "B"},
		{"no longer ready", download, func(s *timeline) { s.devices[1].Ready = false }, ""},
		{"offline", download, func(s *timeline) { s.devices[1].Online = false }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(member("host", Load{}), member("A", tc.demand), member("B", Load{}))
			wantNext(t, s.tick(0), "")
			wantNext(t, s.advance(t, ConfirmFor-time.Nanosecond), "")
			tc.reset(s)
			wantNext(t, s.tick(time.Nanosecond), "")
			wantNext(t, s.advance(t, ConfirmFor), tc.want)
		})
	}
}

func TestCurrentTaskAndPendingTransitionHoldReceiver(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running bool
		blocked bool
	}{
		{"current transfer", true, false},
		{"pending transition", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := start(member("host", Load{}), member("PC", Load{Down: 500}))
			wantNext(t, s.tick(0), "")
			wantNext(t, s.advance(t, ConfirmFor-time.Nanosecond), "")
			s.devices[0].Load.Running, s.blocked = tc.running, tc.blocked
			p := s.advance(t, ConfirmFor+step)
			wantNext(t, p, "")
			if p.Phase != "holding" {
				t.Fatalf("expected protection during %s: %+v", tc.name, p)
			}
			s.devices[0].Load.Running, s.blocked = false, false
			wantNext(t, s.tick(step), "")
			wantNext(t, s.advance(t, ConfirmFor), "PC")
		})
	}
}

func TestManualSelectionAndAcceptedSwitchHoldForFullInterval(t *testing.T) {
	s := start(member("host", Load{}), member("PC", Load{Down: 150}), member("manual", Load{}))
	wantNext(t, s.tick(0), "")
	wantNext(t, s.advance(t, ConfirmFor-time.Nanosecond), "")
	s.target = "manual"
	for _, next := range []string{"PC", "host"} {
		s.e.Changed(s.now)
		p := s.advance(t, HoldFor-time.Nanosecond)
		wantNext(t, p, "")
		if p.Phase != "holding" {
			t.Fatalf("switch interval ended early: %+v", p)
		}
		wantNext(t, s.tick(time.Nanosecond), "")
		wantNext(t, s.advance(t, ConfirmFor), next)
		s.target = next
		s.devices[0].Load.Down, s.devices[1].Load.Down = 600, 0
	}
}
