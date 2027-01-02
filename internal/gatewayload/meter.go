// Package gatewayload estimates downstream web demand from Linux conntrack.
// It never changes kernel settings, sends probes, or persists traffic data.
package gatewayload

import (
	"bufio"
	"bytes"
	"hash/maphash"
	"io"
	"math/bits"
	"net/netip"
	"os"
	"runtime"
	"sync"
	"time"
)

const (
	minInterval = time.Second
	maxInterval = 15 * time.Second
	window      = 5 * time.Second
	maxRows     = 8192
	maxFlows    = 2048
	maxExcluded = 2048
	maxBytes    = 2 << 20
	scanBudget  = 250 * time.Millisecond
	// Ignore short keepalives when renewing a client's activity window.
	minActivityBytes = 1 << 10
)

// Sample reports aggregate activity. Active and NewFlows cover the last five
// seconds of observations. Rates are bytes per second over the latest interval.
type Sample struct {
	IdleUnknown        bool // a flow can be live without reliable byte updates
	OK                 bool // a complete snapshot was available
	Metered            bool // at least one eligible flow had both byte counters
	Active             int
	NewFlows           int
	DownBPS            uint64
	UpBPS              uint64
	demandFlows        int
	otherDown, otherUp uint64
}

// DemandFlows counts new eligible connections observed without a complete
// counter pair. Metered arrivals contribute to NewFlows only. The distinction
// is made per arrival, even when both kinds share the same five-second window.
func (s Sample) DemandFlows() int { return s.demandFlows }

// LoadRates lets unrelated traffic disqualify an idle helper without
// inflating a gateway's score or counting UDP clients as web receivers.
func (s Sample) LoadRates() (uint64, uint64) {
	if s.Active == 0 {
		return add(s.otherDown, s.DownBPS), add(s.otherUp, s.UpBPS)
	}
	return s.DownBPS, s.UpBPS
}

type counters struct {
	down, up uint64
	metered  bool
	other    bool
}

type batch struct {
	at            time.Time
	count, demand int
}

// Meter is safe for concurrent callers. Its zero value is ready for use.
// Only per-meter keyed hashes of clients, flows and the filter survive a read.
type Meter struct {
	mu       sync.Mutex
	seed     maphash.Seed
	scope    uint64
	last     time.Time
	result   Sample
	prev     map[uint64]counters
	next     map[uint64]counters
	active   map[uint64]time.Time
	arrivals [window / minInterval]batch
}

// Read expects the bridge's IPv4 interface prefix with the gateway's host
// bits intact. The first snapshot after a gap, filter change or read failure
// establishes a fresh baseline. Calls within a second reuse the last sample.
// Only established flows visible at a sample can be detected. Without both
// byte counters an existing connection gives no evidence of further activity.
func (m *Meter) Read(now time.Time, lan netip.Prefix, excluded []netip.Addr) Sample {
	return m.read(now, lan, excluded, openConntrack)
}

func openConntrack() (io.ReadCloser, error) {
	if runtime.GOOS != "linux" {
		return nil, os.ErrNotExist
	}
	return os.Open("/proc/net/nf_conntrack")
}

func (m *Meter) read(now time.Time, lan netip.Prefix, excluded []netip.Addr, open func() (io.ReadCloser, error)) Sample {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.IsZero() || !validLAN(lan) || len(excluded) > maxExcluded {
		m.result = Sample{}
		return m.result
	}
	if m.seed == (maphash.Seed{}) {
		m.seed = maphash.MakeSeed()
		m.prev = make(map[uint64]counters)
		m.next = make(map[uint64]counters)
		m.active = make(map[uint64]time.Time)
	}
	filter := newFilter(lan, excluded, m.seed)
	elapsed := now.Sub(m.last)
	// Concurrent callers can acquire the lock out of timestamp order.
	if !m.last.IsZero() && elapsed > -minInterval && elapsed < minInterval {
		if filter.scope != m.scope {
			m.result = Sample{}
		}
		return m.result
	}
	baseline := !m.result.OK || elapsed < 0 || elapsed > maxInterval || filter.scope != m.scope
	m.last, m.scope, m.result = now, filter.scope, Sample{}
	if baseline {
		clear(m.active)
		clear(m.arrivals[:])
	}
	for client, at := range m.active {
		if now.Sub(at) >= window {
			delete(m.active, client)
		}
	}
	start := time.Now()
	file, err := open()
	if err != nil {
		return m.result
	}
	defer file.Close()
	// Reject partial dumps. Missing entries could otherwise appear to be new
	// flows on the next scan. The deadline is checked between procfs reads.
	input := &io.LimitedReader{R: file, N: maxBytes + 1}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 4096)
	clear(m.next)
	var s Sample
	var down, up, otherDown, otherUp uint64
	for row := 1; scanner.Scan(); row++ {
		if row > maxRows || (row%64 == 0 && time.Since(start) > scanBudget) {
			return m.result
		}
		flow, client, total, ok := filter.parse(scanner.Bytes())
		if !ok {
			continue
		}
		if _, duplicate := m.next[flow]; duplicate {
			continue
		}
		if len(m.next) == maxFlows {
			return m.result
		}
		m.next[flow] = total
		if !total.metered || bytes.Contains(scanner.Bytes(), []byte("[OFFLOAD]")) || bytes.Contains(scanner.Bytes(), []byte("[HW_OFFLOAD]")) {
			s.IdleUnknown = true
		}
		old, seen := m.prev[flow]
		// A large lifetime count is reason to withhold an idle grant while
		// establishing a baseline. It is never used as a measured rate.
		large := total.down > 64<<10 || total.up > 32<<10
		if total.other {
			if !baseline && seen && total.metered && old.metered &&
				total.down >= old.down && total.up >= old.up {
				otherDown = add(otherDown, total.down-old.down)
				otherUp = add(otherUp, total.up-old.up)
			} else if large {
				s.IdleUnknown = true
			}
			continue
		}
		s.Metered = s.Metered || total.metered
		if baseline {
			continue
		}
		if !seen {
			s.NewFlows++
			if total.metered {
				s.IdleUnknown = s.IdleUnknown || large
				continue
			}
			s.demandFlows++
		} else {
			if !total.metered || !old.metered || total.down < old.down || total.up < old.up || total == old {
				continue
			}
			received, sent := total.down-old.down, total.up-old.up
			down = add(down, received)
			up = add(up, sent)
			if add(received, sent) < minActivityBytes {
				continue
			}
		}
		m.active[client] = now
		if len(m.active) > maxFlows {
			return m.result
		}
	}
	if scanner.Err() != nil || input.N == 0 || time.Since(start) > scanBudget {
		return m.result
	}
	m.prev, m.next = m.next, m.prev
	if !baseline {
		s.DownBPS, s.UpBPS = rate(down, elapsed), rate(up, elapsed)
		s.otherDown, s.otherUp = rate(otherDown, elapsed), rate(otherUp, elapsed)
	}
	copy(m.arrivals[1:], m.arrivals[:])
	m.arrivals[0] = batch{now, s.NewFlows, s.demandFlows}
	for _, b := range m.arrivals[1:] {
		if now.Sub(b.at) < window {
			s.NewFlows += b.count
			s.demandFlows += b.demand
		}
	}
	s.Active, s.OK = len(m.active), true
	m.result = s
	return s
}

func add(a, b uint64) uint64 {
	if a+b < a {
		return ^uint64(0)
	}
	return a + b
}

func rate(n uint64, elapsed time.Duration) uint64 {
	// elapsed >= one second, so the quotient always fits in uint64.
	hi, lo := bits.Mul64(n, uint64(time.Second))
	q, _ := bits.Div64(hi, lo, uint64(elapsed))
	return q
}
