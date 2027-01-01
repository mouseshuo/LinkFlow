package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestSiteScopedDNS(t *testing.T) {
	for _, tc := range []struct {
		addrs []string
		want  string
	}{
		{nil, "lookup"},
		{[]string{"198.18.7.8", "198.19.1.7"}, "virtual"},
		{[]string{"::ffff:198.18.0.1"}, "virtual"},
		{[]string{"10.4.6.8", "198.18.7.8"}, "protected"},
		{[]string{"127.0.0.1", "192.168.0.1"}, "protected"},
		{[]string{"100.65.0.1"}, "protected"},
		{[]string{"198.18.7.8", "93.184.216.34"}, ""},
	} {
		var ips []netip.Addr
		for _, v := range tc.addrs {
			ips = append(ips, netip.MustParseAddr(v))
		}
		err := checkAnswers(ips)
		if issueCode(err) != tc.want || issueError(tc.want) != err {
			t.Fatalf("%v: %v", tc.addrs, err)
		}
	}
	if issueError("untrusted hostname") != nil || issueCode(errors.New("example.com")) != "" {
		t.Fatal("unexpected peer data in DNS summary")
	}

	now := time.Now()
	p := newScheduler()
	p.clock = func() time.Time { return now }
	opts := []exit{{key: "local", available: true}}
	a := siteKey("a.example.com:443")
	b := siteKey("b.example.com:443")
	if a != siteKey("A.example.com:443") {
		t.Fatal("case caused a separate cooldown")
	}
	reserve := func(site uint64, trial uint64) *metric {
		_, m := p.reserve(opts, nil, true, site, trial)
		return m
	}
	m := reserve(a, 0)
	p.outcome(m, a, 0, errVirtualDNS)
	if m == nil || reserve(a, 0) != nil || reserve(b, 0) != m {
		t.Fatal("one site's resolution affected other sites")
	}
	p.outcome(m, b, 0, errProtectedDNS)
	if !p.describe(opts, true)[0].Available || m.failed != 0 || m.Active.Load() != 0 {
		t.Fatal("site errors should not affect the whole exit")
	}
	if reserve(b, 19) != nil || reserve(a, 19) != m {
		t.Fatal("only an isolated synthetic range can be retried")
	}
	p.outcome(m, a, 19, errVirtualDNS)
	if reserve(a, 19) != nil {
		t.Fatal("failed retry became an infinite retry")
	}
	if reserve(a, 21) != m {
		t.Fatal("failed IP retry blocked a separate file")
	}
	p.outcome(m, a, 21, errVirtualDNS)
	now = now.Add(26 * time.Second)
	if reserve(a, 0) != m || p.describe(opts, true)[0].DNSIssue != "virtual" {
		t.Fatal("short retry or longer diagnostic period missing")
	}
	p.outcome(m, a, 0, nil)
	m.Active.Add(-1)
	now = now.Add(65 * time.Second)
	if p.describe(opts, true)[0].DNSIssue != "" {
		t.Fatal("stale DNS status")
	}
	for i := range 150 {
		m.sites.record(now, uint64(i), "lookup", 0)
	}
	if len(m.sites.blocked) > 32 {
		t.Fatal("unbounded DNS memo")
	}
	p.resetWait()
	if len(m.sites.blocked) != 0 || m.sites.issue(now) != "" {
		t.Fatal("manual refresh did not clear DNS state")
	}
	// Network failures still use the original whole-lane cooldown.
	for range 2 {
		p.outcome(reserve(b, 0), b, 0, errors.New("network failed"))
	}
	if p.describe(opts, true)[0].Available || reserve(a, 0) != nil {
		t.Fatal("network-wide backoff lost")
	}
}

func TestLookupRetryLastResort(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	if lookupFailure(parent) != errLookup {
		t.Fatal("resolver timeout affected the whole exit")
	}
	cancel()
	if !errors.Is(lookupFailure(parent), context.Canceled) {
		t.Fatal("lost caller cancellation")
	}
	p := newScheduler()
	now := time.Now()
	p.clock = func() time.Time { return now }
	opts := []exit{{key: "a", available: true}, {key: "b", available: true}}
	key := siteKey("example.com:443")
	_, m := p.reserve(opts, nil, true, key, 0)
	p.outcome(m, key, 0, errLookup)
	now = now.Add(100 * time.Millisecond)
	_, other := p.reserve(opts, nil, true, key, 0)
	if other == nil || other == m {
		t.Fatal("lookup retry displaced a healthy path")
	}
	p.outcome(other, key, 0, errPeerUnclassified)
	_, probe := p.reserve(opts, nil, true, key, 0)
	if probe != m {
		t.Fatal("all scheduled range retries were suppressed")
	}
	for range 15 {
		_, r := p.reserve(opts[:1], nil, true, key, 0)
		if r != m {
			t.Fatal("another slow lookup exhausted an independent range's retries")
		}
	}
	if _, r := p.reserve(opts[:1], map[string]bool{"a": true}, true, key, 0); r != nil {
		t.Fatal("the same connection retried an already tried exit")
	}
	now = now.Add(time.Second)
	for range 15 {
		p.outcome(m, key, 0, nil)
		m.Active.Add(-1)
	}
	p.outcome(probe, key, 0, nil)
	probe.Active.Add(-1)
	if _, recovered := p.reserve(opts, nil, true, key, 0); recovered != m {
		t.Fatal("normal scheduling did not resume")
	}
	p.outcome(m, key, 0, context.DeadlineExceeded)
	if m.failed != 0 || m.Active.Load() != 0 {
		t.Fatal("caller timeout removed an exit")
	}
}

func TestVerifiedSocketChoice(t *testing.T) {
	const dest = "files.example.com:443"
	const ip = "93.184.216.34"
	for _, tc := range []struct {
		dest, proposed string
		enabled        bool
		err            error
		second         bool
	}{
		{dest, ip, true, errVirtualDNS, true},
		{"files.example.com:8443", ip, true, errVirtualDNS, true},
		{"files.example.com:80", ip, true, errVirtualDNS, false},
		{"files.example.com:8080", ip, true, errVirtualDNS, false},
		{dest, ip, false, errVirtualDNS, false},
		{dest, ip, true, errProtectedDNS, false},
		{dest, ip, true, errLookup, false},
		{dest, ip, true, context.DeadlineExceeded, false},
		{dest, "127.0.0.1", true, errVirtualDNS, false},
		{dest, "192.168.1.100", true, errVirtualDNS, false},
		{dest, "198.18.1.1", true, errVirtualDNS, false},
		{dest, "100.67.0.1", true, errVirtualDNS, false},
		{dest, "169.254.169.254", true, errVirtualDNS, false},
		{dest, "[::1]", true, errVirtualDNS, false},
		{dest, ip + ":80", true, errVirtualDNS, false},
		{ip + ":443", ip, true, errVirtualDNS, false},
	} {
		var calls []string
		c := &controller{}
		c.dial = func(ctx context.Context, addr, source string) (net.Conn, error) {
			if source != "test-nic" {
				t.Fatal("socket source changed")
			}
			calls = append(calls, addr)
			if len(calls) > 1 {
				return nil, errors.New("test connection")
			}
			return nil, tc.err
		}
		plan := incomingPlan(wire{Address: tc.dest, AskAddress: tc.enabled, PublicIP: tc.proposed})
		ctx := context.WithValue(context.Background(), ipPlanKey{}, plan)
		_, err := c.dialExit(ctx, tc.dest, "test-nic")
		_, port, _ := net.SplitHostPort(tc.dest)
		want := []string{tc.dest}
		if tc.second {
			want = append(want, net.JoinHostPort(ip, port))
		}
		if !slices.Equal(calls, want) || err != tc.err {
			t.Fatalf("unexpected socket choice %v for %+v: %v", calls, tc, err)
		}
	}
}
