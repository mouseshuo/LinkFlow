package main

import (
	"context"
	"errors"
	"github.com/hashicorp/yamux"
	"math"
	"net"
	"strconv"
	"sync"
	"time"
)

type exit struct {
	guard                    string
	key, name, owner, source string
	peer                     *yamux.Session
	available                bool
}
type metric struct {
	meter
	last     int64
	lastGood time.Time
	speed    float64
	failed   int
	until    time.Time
	picked   int64
}
type scheduler struct {
	mu              sync.Mutex
	lanes           map[string]*metric
	clock           func() time.Time
	sampled         time.Time
	cursor          int
	serial          int64
	reference       float64
	comparable, low int
	cooldown        time.Time
}

func newScheduler() *scheduler { return &scheduler{lanes: map[string]*metric{}, clock: time.Now} }
func (p *scheduler) stats(key string) *metric {
	if p.lanes[key] == nil {
		p.lanes[key] = &metric{}
	}
	return p.lanes[key]
}
func (p *scheduler) sample(now time.Time) {
	if p.sampled.IsZero() {
		p.sampled = now
		return
	}
	dt := now.Sub(p.sampled).Seconds()
	if dt < .75 {
		return
	}
	p.sampled = now
	total := 0.0
	busy := 0
	for _, x := range p.lanes {
		n := x.In.Load()
		delta := n - x.last
		x.last = n
		if dt > 5 || delta < 32*1024 {
			continue
		}
		mbps := float64(delta) * 8e-6 / dt
		if x.speed == 0 || now.Sub(x.lastGood) > 180*time.Second {
			x.speed = mbps
		} else {
			x.speed = .65*x.speed + .35*mbps
		}
		x.lastGood = now
		total += mbps
		busy++
	}
	// Only compare windows with the same number of busy exits. Sparse tails
	// and short responses should not throw away useful speed observations.
	if busy < 2 || p.comparable != busy {
		p.comparable = busy
		p.reference = total
		p.low = 0
		return
	}
	if total < p.reference*.7 {
		p.low++
	} else {
		p.low = 0
		p.reference = .7*p.reference + .3*total
	}
	if p.low >= 3 {
		p.cooldown = now.Add(15 * time.Second)
		p.low = 0
		p.reference = total
	}
}
func (p *scheduler) weight(x *metric, adaptive bool, now time.Time) float64 {
	if !adaptive || x.speed <= 0 || now.Before(p.cooldown) {
		return 1
	}
	age := now.Sub(x.lastGood).Seconds()
	if age >= 180 {
		return 1
	}
	trust := math.Min(1, (180-age)/135)
	return 1 + trust*(math.Max(.25, math.Min(5, math.Pow(x.speed/20, .8)))-1)
}
func (p *scheduler) describe(exits []exit, adaptive bool) []laneView {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	p.sample(now)
	out := []laneView{}
	for _, e := range exits {
		m := p.stats(e.key)
		v := laneView{ID: e.key, Name: e.name, Owner: e.owner, Available: e.available && !now.Before(m.until), Rx: m.In.Load(), Tx: m.Out.Load(), Active: m.Active.Load(), Weight: p.weight(m, adaptive, now)}
		switch {
		case !e.available:
			v.Status = "未连接"
		case !v.Available:
			v.Status = "稍后重试"
		case v.Active > 0:
			v.Status = "传输中"
		default:
			v.Status = "可用"
		}
		out = append(out, v)
	}
	return out
}
func (p *scheduler) reserve(opts []exit, tried map[string]bool, adaptive bool) (exit, *metric) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	p.sample(now)
	var winner *metric
	var dst exit
	best := math.Inf(1)
	win := 0
	for j := 0; j < len(opts); j++ {
		i := (j + p.cursor) % len(opts)
		e := opts[i]
		if !e.available || tried[e.key] {
			continue
		}
		m := p.stats(e.key)
		if m.until.After(now) {
			continue
		}
		score := float64(m.Active.Load()+1) / p.weight(m, adaptive, now)
		if m.Active.Load() == 0 {
			score = -1
		} // cover idle exits on a new burst
		if winner == nil || score < best || score == best && m.picked < winner.picked {
			winner = m
			dst = e
			best = score
			win = i
		}
		if !adaptive {
			break
		}
	}
	if winner != nil {
		winner.Active.Add(1)
		p.serial++
		winner.picked = p.serial
		p.cursor = (win + 1) % len(opts)
	}
	return dst, winner
}
func (p *scheduler) outcome(m *metric, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ok {
		m.failed = 0
		m.until = time.Time{}
		return
	}
	m.Active.Add(-1)
	m.failed++
	if m.failed >= 2 {
		m.until = p.clock().Add(time.Duration(min(30, 3*m.failed)) * time.Second)
	}
}
func (p *scheduler) resetWait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range p.lanes {
		m.failed = 0
		m.until = time.Time{}
	}
}
func (a *controller) exitsLocked(display bool) []exit {
	id := a.cfg.Local.ID
	result := []exit{}
	if len(a.cfg.Extra) == 0 {
		result = append(result, exit{key: "default", name: a.cfg.Local.Name, owner: id, available: true})
	} else {
		for i, source := range a.cfg.Extra {
			key := "nic-" + digest(source)[:10]
			result = append(result, exit{key: key, name: "本地网卡 " + strconv.Itoa(i+1), owner: id, source: source, available: !display || ownIP(source)})
		}
	}
	if a.mode == "local" {
		return result
	}
	for _, memberID := range sortedIDs(a.cfg.Members) {
		m := a.cfg.Members[memberID]
		p := a.peers[memberID]
		entry := exit{key: memberID, owner: memberID, name: m.Identity.Name}
		if p != nil && p.share && time.Since(p.seen) < 12*time.Second && !p.session.IsClosed() {
			entry.peer = p.session
			entry.available = true
			entry.name = p.id.Name
		}
		if entry.available || display && (p == nil || p.share) {
			result = append(result, entry)
		}
	}
	return a.guardExitsLocked(result)
}

type measuredConn struct {
	net.Conn
	laneID string
	total  *meter
	lane   *metric
	once   sync.Once
}

func (c *measuredConn) Read(b []byte) (int, error) {
	n, e := c.Conn.Read(b)
	c.total.In.Add(int64(n))
	c.lane.In.Add(int64(n))
	return n, e
}
func (c *measuredConn) Write(b []byte) (int, error) {
	n, e := c.Conn.Write(b)
	c.total.Out.Add(int64(n))
	c.lane.Out.Add(int64(n))
	return n, e
}
func (c *measuredConn) Close() error {
	c.once.Do(func() { c.total.Active.Add(-1); c.lane.Active.Add(-1) })
	return c.Conn.Close()
}
func (c *measuredConn) CloseWrite() error { return closeWrite(c.Conn) }

func remoteDial(sess *yamux.Session, kind, dest string) (net.Conn, error) {
	return guardedDial(sess, kind, dest, "")
}
func guardedDial(sess *yamux.Session, kind, dest, guard string) (net.Conn, error) {
	s, err := sess.OpenStream()
	if err != nil {
		return nil, err
	}
	s.SetDeadline(time.Now().Add(12 * time.Second))
	if err = frame(s, wire{Kind: kind, Address: dest, Framed: true, SkipAck: guard}); err != nil {
		s.Close()
		return nil, err
	}
	r, err := readFrame(s, 1024)
	if err != nil || !r.OK {
		s.Close()
		return nil, errors.New("远端出口未能建立连接")
	}
	s.SetDeadline(time.Time{})
	stream := dataStream(s, r.Framed)
	if kind == "open" && classicID.MatchString(r.Exit) {
		return &assignedConn{stream, r.Exit}, nil
	}
	return stream, nil
}
func (a *controller) route(ctx context.Context, addr, owner string) (net.Conn, error) {
	a.mu.Lock()
	if a.mode == "off" || a.target != owner || a.pending != "" || a.quitting {
		a.mu.Unlock()
		return nil, errors.New("目标已切换")
	}
	scope := a.forward.ctx
	opts := a.exitsLocked(false)
	adaptive := a.cfg.Adaptive
	a.mu.Unlock()
	tried := map[string]bool{}
	for len(tried) < min(8, len(opts)) {
		if err := scope.Err(); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e, m := a.pool.reserve(opts, tried, adaptive)
		if m == nil {
			break
		}
		tried[e.key] = true
		var conn net.Conn
		var err error
		if e.peer != nil {
			conn, err = guardedDial(e.peer, "egress", addr, e.guard)
		} else {
			conn, err = a.dial(ctx, addr, e.source)
		}
		a.pool.outcome(m, err == nil)
		if err == nil {
			a.load.Active.Add(1)
			return authorizeStream(scope, &measuredConn{Conn: conn, total: a.load, lane: m, laneID: e.key})
		}
	}
	return nil, errors.New("所有可用出口都未能连接")
}
func (a *controller) open(ctx context.Context, addr string) (net.Conn, error) {
	if !validWeb(addr) {
		return nil, errors.New("仅支持公网 HTTP 和 HTTPS 目标")
	}
	a.mu.Lock()
	memberMode := a.cfg.Parent != nil
	p := a.parent
	active := a.applied
	local := a.cfg.Local.ID
	target, mode, waiting := a.target, a.mode, a.pending
	domains := a.cfg.Domains
	if memberMode {
		active = active && p != nil && a.memberWant && time.Since(a.parentSeen) < 12*time.Second && a.parentStatus.Target == local && a.parentStatus.Mode == "pool" && a.parentStatus.Pending == ""
	}
	scope := a.forward.ctx
	a.mu.Unlock()
	if memberMode && active {
		if c, err := remoteDial(p.session, "open", addr); err == nil {
			return authorizeStream(scope, c)
		}
		// No client bytes have been forwarded at this point.
	}
	if !memberMode && active && mode != "off" && target == local && waiting == "" && (mode != "rules" || matchDomain(addr, domains)) {
		return a.route(ctx, addr, local)
	}
	return a.dial(ctx, addr, "")
}
func (a *controller) exchange(s *yamux.Stream, addr string, egress, framed bool, owner string) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	var out net.Conn
	var err error
	if egress {
		a.mu.Lock()
		scope := a.sharing.ctx
		allowed := a.cfg.Share && a.parent != nil && a.parent.session == s.Session()
		a.mu.Unlock()
		if !allowed {
			return
		}
		out, err = a.dial(ctx, addr, "")
		if err == nil {
			out, err = authorizeStream(scope, out)
		}
	} else {
		out, err = a.route(ctx, addr, owner)
	}
	if err != nil {
		_ = frame(s, wire{})
		return
	}
	defer out.Close()
	if frame(s, wire{OK: true, Framed: framed, Exit: assignedLane(out)}) != nil {
		return
	}
	s.SetDeadline(time.Time{})
	bridgeTCP(dataStream(s, framed), out)
}
