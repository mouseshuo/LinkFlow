package gatewayload

import (
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	bridge = netip.MustParsePrefix("172.22.32.17/23")
	epoch  = time.Unix(1700000000, 0)
)

const (
	pc     = "172.22.32.80"
	phone  = "172.22.33.42"
	server = "1.1.1.1"
)

func row(src string, sport int, dst string, dport int, up, down int) string {
	size := func(n int) string {
		if n < 0 {
			return ""
		}
		return fmt.Sprintf(" packets=7 bytes=%d", n)
	}
	return fmt.Sprintf("ipv4  2 tcp  6 432000 ESTABLISHED src=%s dst=%s sport=%d dport=%d%s src=%s dst=%s sport=%d dport=%d%s [ASSURED] mark=0 use=2\n",
		src, dst, sport, dport, size(up), dst, src, dport, sport, size(down))
}

func source(data string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(data)), nil
	}
}

func sample(m *Meter, sec int, data string) Sample {
	return m.read(epoch.Add(time.Duration(sec)*time.Second), bridge, nil, source(data))
}

func TestNonWebActivityCanPreventLendingButNotElectGateway(t *testing.T) {
	var m Meter
	udp := func(down int) string {
		return strings.Replace(row(phone, 5222, server, 443, 40, down), "tcp  6 432000 ESTABLISHED", "udp 17 180", 1)
	}
	ssh := func(up int) string { return row(pc, 3400, server, 22, up, 40) }
	web := func(down int) string { return row(phone, 5222, server, 443, 100, down) }
	sample(&m, 0, udp(100)+ssh(20))
	s := sample(&m, 2, udp(2000100)+ssh(400020))
	if down, up := s.LoadRates(); !s.OK || s.Metered || s.IdleUnknown || s.Active != 0 || s.NewFlows != 0 ||
		s.DownBPS != 0 || s.UpBPS != 0 || down != 1000000 || up != 200000 {
		t.Fatalf("non-web activity classified as idle or eligible: %+v", s)
	}
	sample(&m, 4, udp(4100000)+web(50))
	s = sample(&m, 6, udp(8100000)+web(4050))
	if down, up := s.LoadRates(); s.Active != 1 || s.NewFlows != 1 || s.DemandFlows() != 0 || down != 2000 || up != 0 {
		t.Fatalf("UDP inflated the web demand signal: %+v", s)
	}
	offloaded := strings.Replace(udp(8300000), "180 src=", "src=", 1)
	s = sample(&m, 12, strings.Replace(offloaded, "[ASSURED]", "[HW_OFFLOAD]", 1))
	if !s.OK || !s.IdleUnknown || s.Active != 0 || s.NewFlows != 0 {
		t.Fatalf("unaccounted UDP marked idle: %+v", s)
	}
}

func ipv6Flow(udp bool, up, down int) string {
	s := row("2001:db8:1::15", 4222, "2001:db8:2::35", 443, up, down)
	s = strings.Replace(s, "ipv4  2", "ipv6  10", 1)
	if udp {
		s = strings.Replace(s, "tcp  6 432000 ESTABLISHED", "udp 17 180", 1)
	}
	return s
}

func TestIPv6TrafficProtectsIdleWithoutCreatingDemand(t *testing.T) {
	var m Meter
	dump := func(tcpDown, udpUp int) string {
		tcp := ipv6Flow(false, 100, tcpDown)
		udp := strings.Replace(ipv6Flow(true, udpUp, 100), "[ASSURED]", "[UNREPLIED]", 1)
		return tcp + udp + tcp
	}
	sample(&m, 0, dump(100, 100))
	s := sample(&m, 2, dump(2000100, 1000100))
	if down, up := s.LoadRates(); !s.OK || s.Metered || s.Active != 0 || s.NewFlows != 0 || s.DemandFlows() != 0 ||
		s.DownBPS != 0 || s.UpBPS != 0 || down != 1000000 || up != 500000 {
		t.Fatalf("IPv6 activity was lost or scored as web traffic: %+v", s)
	}
	if len(m.active) != 0 || len(m.prev) != 2 {
		t.Fatal("IPv6 transport identities were conflated or retained as clients")
	}
	web := func(down int) string { return row(pc, 4222, server, 443, 70, down) }
	sample(&m, 3, dump(2100100, 1100100)+web(50))
	s = sample(&m, 4, dump(5100100, 2100100)+web(12050))
	if down, up := s.LoadRates(); !s.Metered || s.Active != 1 || s.NewFlows != 1 ||
		s.DemandFlows() != 0 || down != 12000 || up != 0 {
		t.Fatalf("IPv6 inflated simultaneous IPv4 demand: %+v", s)
	}
}

func TestUnattributedNewTraffic(t *testing.T) {
	udp := func(up, down int) string {
		return strings.Replace(row(pc, 9000, server, 53, up, down), "tcp  6 432000 ESTABLISHED", "udp 17 120", 1)
	}
	for _, tc := range []struct {
		name    string
		data    string
		unknown bool
	}{
		{"large IPv6 TCP", ipv6Flow(false, 100, 500000), true},
		{"large IPv6 UDP", ipv6Flow(true, 500000, 100), true},
		{"large IPv4 UDP", udp(500000, 100), true},
		{"unmetered IPv6", ipv6Flow(false, -1, -1), true},
		{"unmetered UDP", udp(-1, -1), true},
		{"offloaded IPv6", strings.Replace(ipv6Flow(true, 15, 90), "[ASSURED]", "[HW_OFFLOAD]", 1), true},
		{"small DNS", udp(55, 80), false},
		{"small IPv6", ipv6Flow(false, 12, 54), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m Meter
			for _, sec := range []int{0, 2} {
				s := sample(&m, sec, tc.data)
				if down, up := s.LoadRates(); !s.OK || s.IdleUnknown != tc.unknown || s.Metered || s.Active != 0 ||
					s.NewFlows != 0 || s.DemandFlows() != 0 || down != 0 || up != 0 {
					t.Fatalf("incorrect first-observation protection at %d: %+v", sec, s)
				}
				sample(&m, sec+1, "")
			}
		})
	}
}

func TestIPv6ExclusionsAndLoopback(t *testing.T) {
	const original = "2001:db8:1::15"
	line := ipv6Flow(false, -1, -1)
	var m Meter
	s := m.read(epoch, bridge, []netip.Addr{netip.MustParseAddr(original)}, source(line))
	if s != (Sample{OK: true}) {
		t.Fatalf("excluded IPv6 source influenced load: %+v", s)
	}
	for _, src := range []string{"::", "::1", "ff02::1", "fe80::1", "::ffff:192.168.1.2", "2001:db8:2::35", "bad"} {
		var m Meter
		if got := sample(&m, 0, strings.ReplaceAll(line, original, src)); got != (Sample{OK: true}) {
			t.Errorf("accepted invalid IPv6 source %q: %+v", src, got)
		}
	}
}

func TestByteDeltasAndNAT(t *testing.T) {
	var m Meter
	snat := func(up, down int) string {
		r := row(phone, 3754, server, 443, up, down)
		return strings.Replace(r, "dst="+phone+" sport=443 dport=3754", "dst=100.92.30.77 sport=443 dport=60227", 1)
	}
	redirect := func(up, down int) string {
		r := row(phone, 9012, server, 80, up, down)
		return strings.Replace(r, "src="+server+" dst="+phone+" sport=80", "src=172.22.32.17 dst="+phone+" sport=17938", 1)
	}
	snapshot := func(delta int) string {
		a := snat(50000+delta, 80000+delta*5)
		b := redirect(3100+2*delta, 4000+delta*10)
		c := row(pc, 4428, server, 8443, 200+delta, 1000+delta*5)
		return a + b + c + a
	}
	base := Sample{OK: true, Metered: true}
	if got := sample(&m, 0, snapshot(0)); got != base {
		t.Fatalf("baseline counted existing connections: %+v", got)
	}
	now := epoch.Add(2500 * time.Millisecond)
	got := m.read(now, bridge, nil, source(snapshot(1000)))
	want := Sample{OK: true, Metered: true, Active: 2, DownBPS: 8000, UpBPS: 1600}
	if got != want {
		t.Fatalf("deltas = %+v, want %+v", got, want)
	}
	if got = sample(&m, 4, snapshot(1000)); got != (Sample{OK: true, Metered: true, Active: 2}) {
		t.Fatalf("repeated counters: %+v", got)
	}
	if got = sample(&m, 8, snapshot(1000)); got != base {
		t.Fatalf("idle ESTABLISHED connections still active: %+v", got)
	}
}

func TestNewFlowWindowWithoutAccounting(t *testing.T) {
	var m Meter
	idle := row(pc, 1111, server, 80, -1, -1)
	a := row(phone, 1111, server, 8080, -1, -1)
	b := row(phone, 2222, server, 8080, -1, -1)
	c := row(pc, 1111, "8.8.8.8", 80, -1, -1)
	for _, tt := range []struct {
		at, active, newFlows int
		dump                 string
	}{
		{0, 0, 0, idle},
		{1, 1, 2, idle + a + b + b},
		{2, 2, 3, idle + a + b + c},
		{3, 2, 3, idle + c},
		{5, 2, 3, idle + c},
		{6, 1, 1, idle + c},
		{7, 0, 0, idle + c},
	} {
		got := sample(&m, tt.at, tt.dump)
		want := Sample{OK: true, IdleUnknown: true, Active: tt.active, NewFlows: tt.newFlows, demandFlows: tt.newFlows}
		if got != want || got.DemandFlows() != tt.newFlows {
			t.Fatalf("t=%d got %+v, want %+v", tt.at, got, want)
		}
	}
}

func TestMeteredRequestsAndKeepalives(t *testing.T) {
	var m Meter
	sample(&m, 0, "")
	traffic := func(n int) string {
		return row(pc, 4210, server, 443, 50, 100+n) + row(phone, 4211, server, 80, 52, 120)
	}
	s := sample(&m, 1, traffic(0))
	if !s.OK || !s.Metered || s.NewFlows != 2 || s.DemandFlows() != 0 || s.Active != 0 {
		t.Fatalf("tiny metered arrivals qualified for demand: %+v", s)
	}
	s = sample(&m, 2, traffic(minActivityBytes-1))
	if s.Active != 0 || s.DownBPS != minActivityBytes-1 || s.DemandFlows() != 0 {
		t.Fatalf("below activity threshold: %+v", s)
	}
	total := 2*minActivityBytes - 1
	s = sample(&m, 3, traffic(total))
	if s.Active != 1 || s.DownBPS != minActivityBytes {
		t.Fatalf("real transfer not detected: %+v", s)
	}
	for elapsed := 1; elapsed <= int(window/time.Second); elapsed++ {
		s = sample(&m, 3+elapsed, traffic(total+elapsed*48))
		active := 0
		if time.Duration(elapsed)*time.Second < window {
			active = 1
		}
		if s.Active != active || s.DownBPS != 48 || s.DemandFlows() != 0 {
			t.Fatalf("keepalive changed activity at +%ds: %+v", elapsed, s)
		}
	}
}

func TestDemandFlowWindowsKeepOriginalAccounting(t *testing.T) {
	for _, tc := range []struct {
		name          string
		firstMetered  bool
		lastUnmetered int
	}{
		{"metered then unmetered", true, 1},
		{"unmetered then metered", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m Meter
			flow := func(src string, metered bool) string {
				if metered {
					return row(src, 2410, server, 443, 25, 55)
				}
				return row(src, 2410, server, 443, -1, -1)
			}
			a, b := flow(pc, tc.firstMetered), flow(phone, !tc.firstMetered)
			sample(&m, 0, "")
			sample(&m, 1, a)
			s := sample(&m, 2, a+b+b)
			if !s.Metered || s.Active != 1 || s.NewFlows != 2 || s.DemandFlows() != 1 {
				t.Fatalf("mixed arrivals: %+v", s)
			}
			// A later change in kernel accounting cannot reclassify old arrivals.
			for i, metered := range []bool{true, false} {
				s = sample(&m, 3+i, flow(pc, metered)+flow(phone, metered))
				if s.Metered != metered || s.NewFlows != 2 || s.DemandFlows() != 1 || s.Active != 1 {
					t.Fatalf("accounting changed: %+v", s)
				}
			}
			s = sample(&m, 1+int(window/time.Second), a+b)
			if s.NewFlows != 1 || s.DemandFlows() != tc.lastUnmetered || s.Active != tc.lastUnmetered {
				t.Fatalf("first batch did not expire independently: %+v", s)
			}
			s = sample(&m, 2+int(window/time.Second), a+b)
			if s.NewFlows != 0 || s.DemandFlows() != 0 || s.Active != 0 {
				t.Fatalf("stale arrivals: %+v", s)
			}
		})
	}
}

func TestResetsAndStaleSamples(t *testing.T) {
	var m Meter
	flow := func(up, down int) string { return row(pc, 1150, server, 443, up, down) }
	base := Sample{OK: true, Metered: true}
	sample(&m, 0, flow(100, 10000))
	for _, tt := range []struct {
		at, up, down int
		want         Sample
	}{
		{1, 80, 11000, base}, // one counter regressed
		{2, 90, 10, base},
		{3, -1, -1, Sample{OK: true, IdleUnknown: true}},
		{4, 100, 90000, base}, // accounting re-enabled
		{5, 105, 92000, Sample{OK: true, Metered: true, Active: 1, UpBPS: 5, DownBPS: 2000}},
		{30, 120, 100000, base}, // long gap
		{31, 120, 104000, Sample{OK: true, Metered: true, Active: 1, DownBPS: 4000}},
		{20, 140, 200000, base}, // clock moved back
	} {
		if got := sample(&m, tt.at, flow(tt.up, tt.down)); got != tt.want {
			t.Fatalf("t=%d got %+v, want %+v", tt.at, got, tt.want)
		}
	}
	var restarted Meter
	if got := sample(&restarted, 21, flow(200, 300000)); got != base {
		t.Fatalf("restart: %+v", got)
	}
}

func TestScopeChangesAndExclusions(t *testing.T) {
	var m Meter
	filtered := []netip.Addr{netip.MustParseAddr("::ffff:" + pc), netip.MustParseAddr("172.22.33.254")}
	data := func(n int) string {
		return row(pc, 1555, server, 80, n*10000, n*20000) + row(phone, 2222, server, 443, n*1000, n*2000)
	}
	m.read(epoch, bridge, filtered, source(data(1)))
	reordered := []netip.Addr{filtered[1], netip.MustParseAddr(pc), filtered[0], netip.MustParseAddr("10.1.2.3")}
	got := m.read(epoch.Add(time.Second), bridge, reordered, source(data(2)))
	if got != (Sample{OK: true, Metered: true, Active: 1, UpBPS: 1000, DownBPS: 2000}) {
		t.Fatalf("sender exclusion: %+v", got)
	}
	// A changed filter must invalidate the cache even within the cooldown.
	if got = m.read(epoch.Add(1200*time.Millisecond), bridge, nil, source(data(2))); got.OK {
		t.Fatalf("leaked old scope: %+v", got)
	}
	base := Sample{OK: true, Metered: true}
	if got = sample(&m, 2, data(3)); got != base {
		t.Fatalf("re-admitted sender counted as new: %+v", got)
	}
	other := netip.MustParsePrefix("172.22.32.17/24")
	if got = m.read(epoch.Add(3*time.Second), other, nil, source(data(4))); got != base {
		t.Fatalf("subnet change: %+v", got)
	}
	got = m.read(epoch.Add(4*time.Second), other, nil, source(data(5)))
	if got != (Sample{OK: true, Metered: true, Active: 1, UpBPS: 10000, DownBPS: 20000}) {
		t.Fatalf("across /24 boundary: %+v", got)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestFailedOrPartialSnapshot(t *testing.T) {
	flow := row(pc, 5578, server, 443, 10, 100)
	var tooMany strings.Builder
	for i := 1; i <= maxFlows+1; i++ {
		tooMany.WriteString(row(pc, i, server, 443, 2, 3))
	}
	for name, open := range map[string]func() (io.ReadCloser, error){
		"missing": func() (io.ReadCloser, error) { return nil, os.ErrNotExist },
		"partial": func() (io.ReadCloser, error) {
			return io.NopCloser(io.MultiReader(strings.NewReader(flow), brokenReader{})), nil
		},
		"long line": source(strings.Repeat("a", 4097)),
		"rows":      source(strings.Repeat("udp\n", maxRows+1)),
		"bytes":     source(strings.Repeat(strings.Repeat("x", 1023)+"\n", maxBytes/1024+1)),
		"flows":     source(tooMany.String()),
	} {
		t.Run(name, func(t *testing.T) {
			var m Meter
			sample(&m, 0, "")
			sample(&m, 1, flow)
			if got := m.read(epoch.Add(2*time.Second), bridge, nil, open); got != (Sample{}) {
				t.Fatalf("incomplete result: %+v", got)
			}
			if got := sample(&m, 3, flow+row(phone, 1003, server, 443, 100, 200)); got != (Sample{OK: true, Metered: true}) {
				t.Fatalf("stale history after failure: %+v", got)
			}
		})
	}
}

func TestCachedReadAndConcurrentCallers(t *testing.T) {
	var m Meter
	opens := 0
	open := func() (io.ReadCloser, error) {
		opens++
		return source(row(pc, 2222, server, 80, opens, 20*opens))()
	}
	m.read(epoch, bridge, nil, open)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			got := m.read(epoch.Add(time.Second+time.Duration(i)*time.Millisecond), bridge, nil, open)
			if !got.OK {
				t.Errorf("missing cached sample")
			}
		})
	}
	wg.Wait()
	if opens != 2 {
		t.Fatalf("opened %d times in two intervals", opens)
	}
}
