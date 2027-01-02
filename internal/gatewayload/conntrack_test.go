package gatewayload

import (
	"hash/maphash"
	"math"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func FuzzParseIPv4(f *testing.F) {
	for _, input := range []string{
		"0.0.0.0", "255.255.255.255", "172.22.33.1", "001.2.3.4", "256.1.2.3",
		"1.2.3.", "1..2.3", "1.2.3.4.5", "+4.2.3.1", "::ffff:1.2.3.4", "",
	} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		want, _ := netip.ParseAddr(raw)
		if !want.Is4() {
			want = netip.Addr{}
		}
		if got := parseIPv4([]byte(raw)); got != want {
			t.Fatalf("parseIPv4(%q) = %v, want %v", raw, got, want)
		}
	})
}

func FuzzIPv6Field(f *testing.F) {
	for _, input := range []string{
		"2001:0db8:0001:0000:0000:0000:0000:0015", "2001:0DB8:0001:0000:0000:0000:0000:0015",
		"2001:0db800001:0000:0000:0000:0000:0015", "2001:0db8:0001:0000:0000:0000:0000:00xz",
		"2001:db8::15", "fd00::12", "::1", "::ffff:192.0.2.1", "fe80::1%lan", "1.2.3.4", "",
	} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		ip, _ := netip.ParseAddr(raw)
		want := ip.Is6() && !ip.Is4In6() && ip.IsGlobalUnicast() && ip.Zone() == ""
		var got tuple
		if ok := got.field([]byte("src"), []byte(raw), true); ok != want || (ok && ip != got.src) {
			t.Fatalf("IPv6 field %q: accepted=%v, address=%v", raw, ok, got.src)
		}
	})
}

func TestOnlyEligibleEstablishedFlows(t *testing.T) {
	f := newFilter(bridge, []netip.Addr{netip.MustParseAddr(pc)}, maphash.MakeSeed())
	eligible := func(r string) bool {
		_, _, counters, ok := f.parse([]byte(r))
		return ok && !counters.other
	}
	for _, p := range []int{80, 443, 8080, 8443} {
		for _, dst := range []string{server, "8.8.4.4", "100.128.0.1", "172.32.1.2", "198.20.1.1"} {
			if !eligible(row(phone, 39023, dst, p, 30, 300)) {
				t.Errorf("rejected eligible flow to %s port %d", dst, p)
			}
		}
	}
	for _, src := range []string{
		bridge.Addr().String(), pc, "172.22.32.0", "172.22.33.255", "172.22.31.255", "172.22.34.0",
		"10.0.0.42", "8.8.8.8", "::1", "::ffff:" + phone,
	} {
		if eligible(row(src, 302, server, 80, 2, 3)) {
			t.Errorf("ineligible client %s", src)
		}
	}
	for _, dst := range []string{
		"0.0.0.0", "0.10.2.3", "10.0.0.1", "100.64.0.1", "100.127.255.255", "127.0.0.1",
		"169.254.1.2", "172.16.0.1", "172.31.1.2", "192.0.0.170", "192.0.2.2", "192.88.99.1",
		"192.168.22.2", "198.18.3.4", "198.19.255.254", "198.51.100.2", "203.0.113.1", "224.0.0.251",
		"239.255.255.255", "240.1.2.3", "255.255.255.255", "::1", "::ffff:1.1.1.1", "dns.invalid",
	} {
		if eligible(row(phone, 123, dst, 443, 1, 1)) {
			t.Errorf("non-public destination %s", dst)
		}
	}
	for _, p := range []int{-1, 0, 22, 53, 444, 65535, 65536} {
		if eligible(row(phone, 323, server, p, 1, 1)) {
			t.Errorf("ineligible port %d", p)
		}
	}
	original := row(phone, 9698, server, 443, 4, 12)
	withoutTTL := strings.Replace(original, "432000 ", "", 1)
	if eligible(withoutTTL) {
		t.Fatal("missing timeout on a regular connection")
	}
	for _, tag := range []string{"[OFFLOAD]", "[HW_OFFLOAD]"} {
		if !eligible(strings.Replace(withoutTTL, "[ASSURED]", tag, 1)) {
			t.Errorf("missing timeout with %s", tag)
		}
	}
	for _, edit := range [][2]string{
		{"ipv4  2", "ipv6  10"}, {"tcp  6", "udp 17"}, {"tcp  6", "tcp 17"},
		{"432000", "0"}, {"432000", "invalid"}, {"ESTABLISHED", "TIME_WAIT"},
		{"[ASSURED]", "[UNREPLIED]"}, {"sport=9698", "sport=0"}, {"sport=9698", "sport=42 sport=9698"},
		{"bytes=4", "bytes=wrong"}, {"bytes=4", "bytes=4 bytes=9"}, {"bytes=4", "bytes=18446744073709551616"},
		{"dst=" + server, "dst=" + server + " dst=" + server}, {"dport=443", "dport=443 dport=80"},
		{"src=" + server, "src=172.22.33.94"}, // DNAT to a private service
		{"src=" + server, "src=172.22.32.17"}, // a different router service
		{"sport=443", "sport=17938"}, {"[ASSURED]", "src=" + phone},
	} {
		if eligible(strings.Replace(original, edit[0], edit[1], 1)) {
			t.Errorf("unexpectedly eligible after replacing %q with %q", edit[0], edit[1])
		}
	}
	if eligible("") || eligible(strings.Split(original, "src="+server)[0]) {
		t.Fatal("incomplete row")
	}
}

func TestInvalidScope(t *testing.T) {
	var m Meter
	for _, cidr := range []string{"172.22.32.0/23", "172.22.33.255/23", "10.0.0.3/31", "10.0.0.4/32", "10.0.0.1/4", "1.1.1.1/24", "fd00::1/64"} {
		if got := m.read(epoch, netip.MustParsePrefix(cidr), nil, source("")); got.OK {
			t.Errorf("accepted invalid bridge %s", cidr)
		}
	}
	if m.read(epoch, netip.Prefix{}, nil, source("")).OK ||
		m.read(time.Time{}, bridge, nil, source("")).OK ||
		m.read(epoch, bridge, make([]netip.Addr, maxExcluded+1), source("")).OK {
		t.Fatal("invalid input produced a sample")
	}
}

func TestMixedAccountingAndOverflow(t *testing.T) {
	var m Meter
	old := row(pc, 8089, server, 8080, 1, 5)
	sample(&m, 0, old)
	got := sample(&m, 1, row(pc, 8089, server, 8080, 3, 2005)+row(phone, 2315, server, 80, 1, -1))
	if got != (Sample{OK: true, IdleUnknown: true, Metered: true, Active: 2, NewFlows: 1, demandFlows: 1, DownBPS: 2000, UpBPS: 2}) {
		t.Fatalf("mixed accounting: %+v", got)
	}
	if add(math.MaxUint64-1, 3) != math.MaxUint64 || rate(math.MaxUint64, time.Second) != math.MaxUint64 ||
		rate(math.MaxUint64, 3*time.Second) != math.MaxUint64/3 {
		t.Fatal("overflow in byte rate")
	}
}

func TestOffloadedConnectionDoesNotProveIdle(t *testing.T) {
	for _, flag := range []string{"[OFFLOAD]", "[HW_OFFLOAD]"} {
		var m Meter
		line := strings.TrimSpace(row(pc, 2200, server, 443, 100, 200)) + " " + flag + "\n"
		sample(&m, 0, line)
		got := sample(&m, 7, line)
		if !got.OK || !got.IdleUnknown || got.Active != 0 {
			t.Fatal(got)
		}
	}
}

func BenchmarkReadSnapshot(b *testing.B) {
	var dump strings.Builder
	for i := 1; i <= 512; i++ {
		dump.WriteString(row(phone, i, server, 443, i+100, i+1000))
	}
	benchmarkSnapshot(b, dump.String())
}

func BenchmarkReadIPv6Snapshot(b *testing.B) {
	const src = "2001:0db8:0001:0000:0000:0000:0000:0015"
	const dst = "2001:0db8:0002:0000:0000:0000:0000:0035"
	var dump strings.Builder
	for i := 1; i <= 512; i++ {
		line := row(src, i, dst, 443, i+100, i+1000)
		dump.WriteString(strings.Replace(line, "ipv4  2", "ipv6  10", 1))
	}
	benchmarkSnapshot(b, dump.String())
}

func benchmarkSnapshot(b *testing.B, dump string) {
	open := source(dump)
	var m Meter
	m.read(epoch, bridge, nil, open)
	m.read(epoch.Add(time.Second), bridge, nil, open)
	now := epoch.Add(time.Second)
	b.ReportAllocs()
	b.SetBytes(int64(len(dump)))
	for b.Loop() {
		now = now.Add(time.Second)
		if result := m.read(now, bridge, nil, open); !result.OK {
			b.Fatal("snapshot rejected")
		}
	}
}
