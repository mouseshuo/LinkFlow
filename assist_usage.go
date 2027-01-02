package main

import (
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/activity"
	"github.com/mouseshuo/LinkFlow/internal/assist"
	"github.com/mouseshuo/LinkFlow/internal/gatewayload"
)

// Only compact activity bands can cross an authenticated heartbeat. Physical
// device counters, process names and downstream client identities stay local.
type usageMessage struct {
	Generation uint64
	AgeMS      int64 `json:",omitempty"`
	Load       assist.Load
}
type nativeUsage struct {
	assist.Load
	AgeMS   int64
	Session uint64
}
type deviceReading struct {
	load    assist.Load
	at      time.Time
	session uint64
}

// De-duplicate reporting members who use a direct LAN session but do not
// share an exit. No new interface addresses are requested from them. This
// separate, transient list must never change the gateway's forwarding rules.
func (a *controller) gatewayUsageSkipLocked(now time.Time) []string {
	if !a.assist.enabled {
		return nil
	}
	var addrs []string
	for _, p := range a.peers {
		if !p.share && !p.gateway && p.directLAN != "" && p.usage.fresh(now) {
			addrs = append(addrs, p.directLAN)
		}
	}
	slices.Sort(addrs)
	return validLAN(slices.Compact(addrs))
}

func (v deviceReading) fresh(now time.Time) bool {
	return v.load.Valid() && !v.at.IsZero() && !v.at.After(now) && now.Sub(v.at) <= assist.Fresh
}

func (v nativeUsage) reading(now time.Time) (deviceReading, bool) {
	if v.AgeMS < 0 || v.AgeMS > assist.Fresh.Milliseconds() || v.Session == 0 || !v.Load.Valid() {
		return deviceReading{}, false
	}
	return deviceReading{v.Load, now.Add(-time.Duration(v.AgeMS) * time.Millisecond), v.Session}, true
}

func (a *controller) receiveUsageLocked(p *peer, m *usageMessage) {
	if !a.assist.enabled || m == nil || m.Generation != a.assist.gen || !m.Load.Valid() ||
		m.AgeMS < 0 || m.AgeMS > assist.Fresh.Milliseconds() {
		p.usage = deviceReading{}
		return
	}
	if p.usage.load.Seq >= m.Load.Seq {
		return
	}
	if p.usage.session == 0 {
		a.usageEpoch++
		p.usage.session = a.usageEpoch
	}
	p.usage.load, p.usage.at = m.Load, time.Now().Add(-time.Duration(m.AgeMS)*time.Millisecond)
}

// A sharing member carries both the request and the reply on the tunnel and
// on the outward socket. Count each once, and subtract from both directions.
type forwardMeter struct {
	net.Conn
	owner *controller
}

func (c *forwardMeter) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.owner.forwarded.Add(uint64(n))
	}
	return n, err
}
func (c *forwardMeter) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.owner.forwarded.Add(uint64(n))
	}
	return n, err
}
func (c *forwardMeter) CloseWrite() error { return closeWrite(c.Conn) }

type usageMeter struct {
	gen, seq  uint64
	at        time.Time
	prev      activity.Counters
	forwarded uint64
	gateway   gatewayload.Meter
}

func rateBand(bytes uint64, dt time.Duration) uint32 {
	if bytes == 0 || dt <= 0 {
		return 0
	}
	return uint32(min(1<<20, 1+float64(bytes-1)/dt.Seconds()/assist.Unit))
}

func (m *usageMeter) measure(now time.Time, current activity.Counters, forwarded uint64, running bool) assist.Load {
	prev, old, dt := m.prev, m.forwarded, now.Sub(m.at)
	m.prev, m.forwarded, m.at = current, forwarded, now
	if !prev.OK || !current.OK || prev.Epoch != current.Epoch || current.RX < prev.RX || current.TX < prev.TX ||
		dt < 500*time.Millisecond || dt > assist.Fresh || forwarded < old {
		return assist.Load{}
	}
	down, up, relay := current.RX-prev.RX, current.TX-prev.TX, forwarded-old
	if relay > min(down, up) && relay-min(down, up) > 256<<10 {
		return assist.Load{}
	}
	// Subtract measured payload only. Give uncertain overhead to the owner
	// rather than treating unmeasured activity as permission to borrow.
	down -= min(down, relay)
	up -= min(up, relay)
	m.seq++
	return assist.Load{Seq: m.seq, Down: rateBand(down, dt), Up: rateBand(up, dt), Relay: rateBand(relay, dt), Running: running}
}

func (m *usageMeter) gatewayLoad(now time.Time, skip []string) assist.Load {
	card, err := net.InterfaceByName(gatewayInterface)
	if err != nil || card.Flags&net.FlagUp == 0 {
		return assist.Load{}
	}
	addrs, err := card.Addrs()
	if err != nil {
		return assist.Load{}
	}
	excluded := make([]netip.Addr, 0, len(skip))
	for _, raw := range skip {
		if ip, err := netip.ParseAddr(raw); err == nil && ip.Is4() {
			excluded = append(excluded, ip)
		}
	}
	for _, addr := range addrs {
		lan, e := netip.ParsePrefix(addr.String())
		if e != nil || !lan.Addr().Is4() || !lan.Addr().IsPrivate() || lan.Bits() < 8 || lan.Bits() > 30 {
			continue
		}
		s := m.gateway.Read(now, lan, excluded)
		if !s.OK {
			return assist.Load{}
		}
		m.seq++
		// We have a valid snapshot with no qualifying demand. Unmetered
		// background traffic forbids lending but need not pin a receiver.
		if s.IdleUnknown && s.Active == 0 {
			return assist.Load{Seq: m.seq, Gateway: true, IdleUnknown: true}
		}
		down, up := s.LoadRates()
		return assist.Load{Seq: m.seq, Gateway: true, Clients: s.Active, NewFlows: min(8192, s.DemandFlows()), Down: rateBand(down, time.Second), Up: rateBand(up, time.Second)}
	}
	return assist.Load{}
}

func (a *controller) watchAssist() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var meter usageMeter
	var parent *peer
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()
		a.mu.Lock()
		joined, p := a.cfg.Parent != nil, a.parent
		var gen uint64
		var skip []string
		gateway := joined && a.cfg.Backend == "router"
		if joined {
			if v := a.parentStatus.Assist; v != nil && v.Mode == "auto" && p != nil && time.Since(a.parentSeen) < assist.Fresh {
				gen = v.Generation
				if gateway {
					host, _, _ := net.SplitHostPort(a.cfg.Parent.Address)
					skip = append([]string{host}, a.gatewaySkip...)
					skip = append(skip, a.usageSkip...)
				}
			}
		} else if a.assist.enabled {
			gen = a.assist.gen
		}
		if gen == 0 || parent != p || meter.gen != gen {
			a.localUsage = deviceReading{}
		}
		a.mu.Unlock()
		if gen == 0 {
			parent = nil
			meter = usageMeter{}
			continue
		}
		if parent != p || meter.gen != gen {
			parent = p
			meter = usageMeter{gen: gen}
		}
		running := a.download.view().Running || a.unifiedHost() && a.desktop.engine.download.view().Running
		var load assist.Load
		if gateway {
			load = meter.gatewayLoad(now, skip)
			load.Running = running
		} else {
			fwd := a.forwarded.Load()
			if !joined {
				// Only subtract host forwarding while it is lending to a peer.
				// A target change resets the counter baseline conservatively.
				s := a.state()
				if s.Target != s.LocalID {
					fwd += uint64(a.load.In.Load() + a.load.Out.Load())
					if s.Unified {
						for _, l := range s.Lanes {
							if isNativeLane(l.ID) && l.Rx > 0 {
								fwd += uint64(l.Rx)
							}
						}
					}
				}
			}
			load = meter.measure(now, activity.Read(), fwd, running)
			if load.Down >= 8 && load.Relay == 0 && !running {
				load.Web = a.recentWeb.Load() > now.UnixMilli() || activity.WebDemand()
			}
		}
		a.mu.Lock()
		if p == a.parent && joined == (a.cfg.Parent != nil) {
			a.localUsage = deviceReading{load, now, gen}
		}
		a.mu.Unlock()
		if !joined {
			a.advanceAssist(time.Now())
		}
	}
}
