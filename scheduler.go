package main

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

type exit struct {
	guard                    string
	key, name, owner, source string
	peer                     *yamux.Session
	available                bool
}
type metric struct {
	meter
	sites                  siteHealth
	last                   int64
	lastGood               time.Time
	speed                  float64
	failed                 int
	until                  time.Time
	picked                 int64
	attempts, dialFailures int64
	recentFailure          time.Time
	noReplies              int64
	noReplyUntil           time.Time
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
		v.Attempts, v.DialFailures, v.NoReplies = m.attempts, m.dialFailures, m.noReplies
		if e.available {
			v.DNSIssue = m.sites.issue(now)
		}
		switch {
		case !e.available:
			v.Status = "未连接"
		case !v.Available:
			v.RetrySeconds = int64(math.Ceil(m.until.Sub(now).Seconds()))
			v.Status = "稍后重试"
		case v.Active > 0:
			v.Status = "连接中"
			if now.Sub(m.lastGood) < 3*time.Second {
				v.Status = "传输中"
			}
		case now.Before(m.noReplyUntil):
			v.Status = "目标无响应"
		case now.Before(m.recentFailure):
			v.Status = "目标连接失败"
		default:
			v.Status = "可用"
		}
		out = append(out, v)
	}
	return out
}
func (p *scheduler) reserve(opts []exit, tried map[string]bool, adaptive bool, key, trial uint64) (exit, *metric) {
	return p.reserveFor(opts, tried, adaptive, key, trial, nil)
}

func (p *scheduler) reserveFor(opts []exit, tried map[string]bool, adaptive bool, key, trial uint64, trace *traceSpan) (exit, *metric) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	p.sample(now)
	var winner *metric
	var dst exit
	best := math.Inf(1)
	win := 0
	retry := -1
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
		if m.sites.skip(now, key, trial) {
			if retry < 0 && m.sites.canProbe(key) {
				retry = i
			}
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
	// Prefer healthy paths. If all remaining paths had transient errors,
	// each parallel range still needs a chance to recover. Each route's
	// tried set bounds its attempts, independently of other connections.
	if winner == nil && retry >= 0 {
		win, dst = retry, opts[retry]
		winner = p.stats(dst.key)
	}
	if winner != nil {
		if trace != nil {
			switch {
			case best == math.Inf(1):
				trace.row.Reason = "site-probe"
			case !adaptive:
				trace.row.Reason = "round"
			case best < 0:
				trace.row.Reason = "idle"
			case now.Before(p.cooldown):
				trace.row.Reason = "guard"
			default:
				trace.row.Reason = "weighted"
			}
		}
		winner.Active.Add(1)
		winner.attempts++
		p.serial++
		winner.picked = p.serial
		p.cursor = (win + 1) % len(opts)
	}
	return dst, winner
}
func (p *scheduler) outcome(m *metric, key, trial uint64, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		m.failed = 0
		m.recentFailure = time.Time{}
		m.until = time.Time{}
		// Completing a concurrent dial does not undo a no-response
		// observation. Only a stream with return data clears that one.
		if m.sites.blocked[key].reason != "empty" {
			delete(m.sites.blocked, key)
		}
		return
	}
	m.Active.Add(-1)
	m.dialFailures++
	// A negative dial reply proves that the control tunnel is alive. Do
	// not disable an entire phone because one CDN address is unreachable.
	if errors.Is(err, errExitDestination) {
		now := p.clock()
		m.recentFailure = now.Add(25 * time.Second)
		m.sites.record(now, key, "destination", trial)
		return
	}
	kind := issueCode(err)
	if errors.Is(err, errPeerUnclassified) {
		kind = "unclassified"
	}
	if kind != "" {
		m.sites.record(p.clock(), key, kind, trial)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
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
		m.sites = siteHealth{}
		m.noReplyUntil = time.Time{}
		m.recentFailure = time.Time{}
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
	if a.assist.enabled && !display {
		now := time.Now()
		for i := range result {
			if !a.canHelpLocked(result[i].owner, a.target, now) {
				result[i].available = false
			}
		}
	}
	return a.guardExitsLocked(result)
}

type measuredConn struct {
	net.Conn
	trace  *traceSpan
	laneID string
	total  *meter
	lane   *metric
	once   sync.Once
}

func (c *measuredConn) Read(b []byte) (int, error) {
	if c.trace != nil {
		c.trace.ops.Add(1)
		defer c.trace.release()
	}
	n, e := c.Conn.Read(b)
	if c.trace != nil {
		c.trace.received(n)
		c.trace.ended(e)
	}
	c.total.In.Add(int64(n))
	c.lane.In.Add(int64(n))
	return n, e
}
func (c *measuredConn) Write(b []byte) (int, error) {
	if c.trace != nil {
		c.trace.ops.Add(1)
		defer c.trace.release()
	}
	n, e := c.Conn.Write(b)
	if c.trace != nil {
		c.trace.tx.Add(int64(n))
		c.trace.ended(e)
	}
	c.total.Out.Add(int64(n))
	c.lane.Out.Add(int64(n))
	return n, e
}
func (c *measuredConn) Close() error {
	c.once.Do(func() {
		c.total.Active.Add(-1)
		c.lane.Active.Add(-1)
		if c.trace != nil {
			c.trace.closeUS.CompareAndSwap(0, c.trace.us()+1)
			c.trace.release()
		}
	})
	return c.Conn.Close()
}
func (c *measuredConn) CloseWrite() error { return closeWrite(c.Conn) }

func remoteDial(sess *yamux.Session, kind, dest string) (net.Conn, error) {
	return guardedDial(sess, kind, dest, "", ipPlan{})
}

// Keep the existing public error and scheduler classification while giving
// local diagnostics a bounded reason for a failed response frame.
type peerDialFailure string

func (peerDialFailure) Error() string { return "远端出口未能建立连接" }

func guardedDial(sess *yamux.Session, kind, dest, guard string, plan ipPlan) (net.Conn, error) {
	s, err := sess.OpenStream()
	if err != nil {
		return nil, err
	}
	s.SetDeadline(time.Now().Add(12 * time.Second))
	header := wire{Kind: kind, Address: dest, Framed: true, SkipAck: guard}
	if plan.validFor(dest) {
		header.AskAddress = true
		header.PublicIP = plan.ip
		if plan.ip != "" && kind == "open" {
			header.FileTrial = plan.trial
		}
	}
	if err = frame(s, header); err != nil {
		s.Close()
		return nil, err
	}
	r, err := readFrame(s, 1024)
	if err != nil || !r.OK {
		s.Close()
		if err == nil && kind == "egress" {
			if issue := issueError(r.Error); issue != nil {
				return nil, issue
			}
			// A legacy exit sends an empty failure frame, without a DNS
			// classification. Avoid penalizing unrelated destinations.
			if r.Error == "transport" {
				return nil, errExitDestination
			}
			return nil, errPeerUnclassified
		}
		if err == nil {
			return nil, peerDialFailure("refused")
		}
		if traceEnd(err) == "timeout" {
			return nil, peerDialFailure("timeout")
		}
		if sess.IsClosed() || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, peerDialFailure("session")
		}
		return nil, peerDialFailure("frame")
	}
	s.SetDeadline(time.Time{})
	stream := dataStream(s, r.Framed)
	id := ""
	if kind == "open" && classicID.MatchString(r.Exit) {
		id = r.Exit
	}
	var address addressInfo
	if header.AskAddress && publicV4(r.PublicIP) && (!r.Reused || r.PublicIP == plan.ip) {
		address = addressInfo{ip: r.PublicIP, reused: r.Reused}
	}
	if id != "" || address.ip != "" {
		return &assignedConn{Conn: stream, laneID: id, address: address}, nil
	}
	return stream, nil
}
func (a *controller) route(ctx context.Context, addr, owner string) (result net.Conn, resultErr error) {
	a.mu.Lock()
	if a.mode == "off" || a.target != owner || a.pending != "" || a.quitting {
		a.mu.Unlock()
		return nil, errors.New("目标已切换")
	}
	if a.assistChanging.Load() {
		a.mu.Unlock()
		return nil, errAssistBusy
	}
	scope := a.forward.ctx
	a.openFlows.Add(1)
	release := sync.OnceFunc(func() { a.openFlows.Add(-1) })
	defer func() {
		if result == nil {
			release()
		}
	}()
	if a.unifiedHost() {
		d := a.desktop
		a.mu.Unlock()
		c, err := d.openPool(ctx, addr)
		if err != nil {
			return nil, err
		}
		return authorizeCounted(scope, c, release)
	}
	opts := a.exitsLocked(false)
	adaptive := a.cfg.Adaptive
	a.mu.Unlock()
	tried := map[string]bool{}
	key := siteKey(addr)
	plan := planFor(ctx, addr)
	session := a.traces.current()
	parent := ""
	if session != nil {
		if h, _ := ctx.Value(traceKey{}).(*traceHTTP); h != nil && h.s == session {
			parent = h.row.ID
		} else {
			parent = traceID()
		}
	}
	for len(tried) < 8 {
		if err := scope.Err(); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(tried) != 0 {
			// A failed dial can outlive an idle grant or a sharing session.
			// Never retry using the original snapshot of eligible providers.
			a.mu.Lock()
			opts = a.exitsLocked(false)
			a.mu.Unlock()
			if !slices.ContainsFunc(opts, func(e exit) bool { return e.available && !tried[e.key] }) {
				break
			}
		}
		x := session.begin("wire", parent, addr)
		e, m := a.pool.reserveFor(opts, tried, adaptive, key, plan.trial, x)
		if m == nil {
			if x != nil {
				x.finish("unavailable")
			}
			break
		}
		tried[e.key] = true
		if x != nil {
			x.row.Attempt = len(tried)
		}
		x.selected(e)
		dialStart := time.Now()
		var conn net.Conn
		var err error
		if e.peer != nil {
			conn, err = guardedDial(e.peer, "egress", addr, e.guard, plan)
		} else {
			conn, err = a.dialExit(ctx, addr, e.source)
		}
		x.dial(dialStart, err)
		a.pool.outcome(m, key, plan.trial, err)
		if err == nil {
			a.load.Active.Add(1)
			return authorizeCounted(scope, &measuredConn{Conn: conn, total: a.load, lane: m, laneID: e.key, trace: x}, release)
		}
	}
	return nil, errors.New("所有可用出口都未能连接")
}
func (a *controller) open(ctx context.Context, addr string) (out net.Conn, err error) {
	if !validWeb(addr) {
		return nil, errors.New("仅支持公网 HTTP 和 HTTPS 目标")
	}
	defer func() {
		if err == nil && out != nil {
			a.recentWeb.Store(time.Now().Add(12 * time.Second).UnixMilli())
		}
	}()
	a.mu.Lock()
	memberMode := a.cfg.Parent != nil
	p := a.parent
	rev := a.parentStatus.Revision
	active := a.applied
	local := a.cfg.Local.ID
	target, mode, waiting := a.target, a.mode, a.pending
	domains := a.cfg.Domains
	var ownEligible, ownFirst bool
	if memberMode {
		active = active && p != nil && a.memberWant && time.Since(a.parentSeen) < 12*time.Second && a.parentStatus.Target == local && a.parentStatus.Mode == "pool" && a.parentStatus.Pending == ""
		if active {
			ownEligible, ownFirst = a.receiverTurnLocked()
		}
	}
	scope := a.forward.ctx
	a.mu.Unlock()
	if memberMode && active {
		var ownErr error
		if ownFirst {
			var direct net.Conn
			direct, ownErr = a.ownReceiverSocket(ctx, scope, p, rev, addr, local)
			if ownErr == nil || ctx.Err() != nil || scope.Err() != nil {
				return direct, ownErr
			}
		}
		if c, err := guardedDial(p.session, "open", addr, "", planFor(ctx, addr)); err == nil {
			return authorizeStream(scope, c)
		}
		// No client bytes have been forwarded at this point.
		if ownErr != nil {
			if errors.Is(ownErr, errAssistBusy) {
				return a.dialExit(ctx, addr, "")
			}
			return nil, ownErr
		}
		if ownEligible {
			c, err := a.ownReceiverSocket(ctx, scope, p, rev, addr, local)
			if !errors.Is(err, errAssistBusy) {
				return c, err
			}
		}
	}
	if !memberMode && active && mode != "off" && target == local && waiting == "" && (mode != "rules" || matchDomain(addr, domains)) {
		c, err := a.route(ctx, addr, local)
		if !errors.Is(err, errAssistBusy) {
			return c, err
		}
		// No socket was handed to a client. During a conditional handoff
		// a new local connection may still use the original network.
		return a.dialExit(ctx, addr, "")
	}
	return a.dial(ctx, addr, "")
}
func (a *controller) exchange(s *yamux.Stream, req wire, egress bool, owner string) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	addr, framed := req.Address, req.Framed
	plan := incomingPlan(req)
	if plan.dest != "" {
		ctx = context.WithValue(ctx, ipPlanKey{}, plan)
	}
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
		out, err = a.dialExit(ctx, addr, "")
		if err == nil {
			out, err = authorizeStream(scope, &forwardMeter{Conn: out, owner: a})
		}
	} else {
		out, err = a.route(ctx, addr, owner)
	}
	if err != nil {
		code := issueCode(err)
		if code == "" && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			code = "transport"
		}
		_ = frame(s, wire{Error: code})
		return
	}
	defer out.Close()
	reply := wire{OK: true, Framed: framed, Exit: assignedLane(out)}
	if plan.dest != "" {
		info := fileAddress(out)
		reply.PublicIP, reply.Reused = info.ip, info.reused
	}
	if frame(s, reply) != nil {
		return
	}
	s.SetDeadline(time.Time{})
	bridgeTCP(dataStream(s, framed), out)
}
