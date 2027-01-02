package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

func (d *desktopSystem) poolSocket(ctx context.Context, request string) (net.Conn, error) {
	c := d.engine.legacy
	socket, err := (&tls.Dialer{Config: c.tls}).DialContext(ctx, "tcp4", c.address)
	if err != nil {
		return nil, err
	}
	end, _ := ctx.Deadline()
	socket.SetDeadline(end)
	if _, err = io.WriteString(socket, "LF3|console|"+c.key+"|"+request+"\n"); err != nil {
		socket.Close()
		return nil, err
	}
	return socket, nil
}

func (d *desktopSystem) renewPool() {
	a, p := d.group, d.pool
	sys := d.engine.state()
	if p.next.ID != "" && time.Now().After(p.until) {
		a.mu.Lock()
		p.next = command{}
		a.eventLocked("设备", "等待主机接入超时，已取消切换")
		a.mu.Unlock()
	}
	if !sys.Online || sys.Mode != "pool" || sys.Pending != "" || sys.Target != sys.HostID {
		a.mu.Lock()
		if a.mode == "pool" {
			if !sys.Online && a.assist.enabled {
				a.receiverLostLocked(a.target, "主机调度暂时离线")
			} else {
				a.fallbackLocked("主机调度已变化，已收回设备接入")
			}
			a.notify()
		}
		a.mu.Unlock()
	}
	if !sys.Online || sys.Mode != "pool" {
		return
	}
	a.mu.Lock()
	count := len(d.sharedLocked())
	lend := a.mode == "pool" && a.target != a.cfg.Local.ID && a.pending == ""
	lease, auto := d.leaseLocked(sys, count, lend)
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(a.ctx, 2500*time.Millisecond)
	defer cancel()
	socket, err := d.poolSocket(ctx, lease)
	if err == nil {
		defer socket.Close()
		var response [3]byte
		_, readErr := io.ReadFull(socket, response[:])
		if readErr == nil && string(response[:]) == "ok\n" {
			p.accepted, p.assistLease = p.serial, auto
			p.mu.Lock()
			p.refreshed = time.Now()
			p.lending = lend
			p.mu.Unlock()
			if p.next.ID != "" && sys.Target == sys.HostID && !sys.Busy && sys.Pending == "" && !strings.Contains(sys.Note, "恢复原网络") {
				err := a.groupControl(p.next, p.actor)
				a.mu.Lock()
				p.next = command{}
				if err != nil {
					a.eventLocked("设备", err.Error())
				}
				a.mu.Unlock()
			}
			return
		}
	}
	if lend && !p.ready(false) {
		a.mu.Lock()
		if a.assist.enabled {
			a.receiverLostLocked(a.target, "系统调度连接中断")
		} else {
			a.fallbackLocked("系统调度连接中断，已切回主机")
		}
		a.notify()
		a.mu.Unlock()
	}
}

func (d *desktopSystem) startPool() {
	p := d.pool
	ctx := d.group.ctx
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			p.changes.Lock()
			d.renewPool()
			p.changes.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-p.wake:
			}
		}
	}()
	go func() {
		slots := make(chan struct{}, 32)
		for {
			c, err := p.listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() { defer func() { <-slots }(); defer c.Close(); d.serveExit(c) }()
			default:
				c.Close()
			}
		}
	}()
}

func (d *desktopSystem) openPool(ctx context.Context, dest string) (net.Conn, error) {
	return d.openPoolStream(ctx, dest, nil)
}

// Collapse concurrent misses into one bounded renewal. The shared work uses
// the controller's lifetime, while each caller can abandon its own wait.
func (p *groupPool) ensureReady(ctx context.Context, lend bool, renew func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	if p.readyLocked(lend) {
		p.mu.Unlock()
		return nil
	}
	done := p.renewing
	if lend {
		p.renewLend = true
	}
	if done == nil {
		done = make(chan struct{})
		p.renewing = done
		go func() {
			p.changes.Lock()
			p.mu.Lock()
			required := p.renewLend
			ready := p.readyLocked(required)
			p.mu.Unlock()
			if !ready {
				renew()
			}
			p.mu.Lock()
			// A member can join a weaker file renewal after it starts.
			// Only retry a confirmed base lease that lacks lending.
			if p.renewLend && !required && p.readyLocked(false) && !p.lending {
				p.mu.Unlock()
				renew()
				p.mu.Lock()
			}
			p.renewLend = false
			p.renewing = nil
			close(done)
			p.mu.Unlock()
			p.changes.Unlock()
		}()
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		if err := ctx.Err(); err != nil {
			return err
		}
		if !p.ready(lend) {
			return errors.New("系统调度尚未就绪")
		}
		return nil
	}
}

func (d *desktopSystem) openPoolStream(ctx context.Context, dest string, file *traceSpan) (net.Conn, error) {
	host, port, err := net.SplitHostPort(dest)
	if err != nil || !validWeb(dest) {
		return nil, errors.New("invalid web destination")
	}
	ctx, cancel := context.WithTimeout(ctx, 9500*time.Millisecond)
	defer cancel()
	ips := []netip.Addr{}
	if ip, e := netip.ParseAddr(host); e == nil {
		ips = append(ips, ip)
	} else {
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip4", host+".")
		if err != nil {
			return nil, lookupFailure(ctx)
		}
	}
	if err = checkAnswers(ips); err != nil {
		return nil, err
	}
	var ip string
	for _, v := range ips {
		if public(v.Unmap()) {
			ip = v.Unmap().String()
			break
		}
	}
	if ip == "" {
		return nil, errors.New("no public destination")
	}
	if err := d.pool.ensureReady(ctx, file == nil, d.renewPool); err != nil {
		return nil, err
	}
	prefix := "group-open"
	var sys snapshot
	if file == nil {
		sys = d.engine.state()
		if sys.nativeReceipt {
			prefix = "group-open-v2"
		}
	}
	op := prefix + "|" + d.pool.secret + "|" + ip + "|" + port
	if file != nil {
		op = "group-file|" + d.pool.secret + "|" + ip + "|" + port + "|" + file.s.id + "|" + file.row.ID
	}
	socket, err := d.poolSocket(ctx, op)
	if err != nil {
		return nil, err
	}
	var ack [10]byte
	if _, err = io.ReadFull(socket, ack[:]); err != nil || ack[0] != 5 || ack[1] != 0 || ack[3] != 1 {
		socket.Close()
		return nil, errors.New("系统出口连接失败")
	}
	lane := "system"
	if sys.nativeReceipt {
		var proof [17]byte
		if _, err := io.ReadFull(socket, proof[:]); err != nil {
			socket.Close()
			return nil, errors.New("出口回执不完整")
		}
		lane = d.pool.receiptLane(sys, proof)
	}
	socket.SetDeadline(time.Time{})
	return &assignedConn{Conn: socket, laneID: lane, address: addressInfo{ip: ip}}, nil
}

// The extra bytes are negotiated on the loopback controller connection.
// A service ordinal refers to the dashboard's stable lane order. A shared
// connection must match the digest of a live, authenticated callback.
func (p *groupPool) receiptLane(sys snapshot, proof [17]byte) string {
	if n := int(proof[0]); n == 255 {
		p.mu.Lock()
		id := p.receipts[hex.EncodeToString(proof[1:])]
		p.mu.Unlock()
		if id != "" && classicID.MatchString(id) {
			return id
		}
	} else if n > 0 && n <= len(sys.Lanes) {
		id := sys.Lanes[n-1].ID
		if classicID.MatchString(id) && len(id)+len("system-") <= 40 {
			return "system-" + id
		}
	}
	return "system"
}

func (p *groupPool) registerReceipt(key, id string) func() {
	p.mu.Lock()
	if p.receipts == nil {
		p.receipts = make(map[string]string)
	}
	if _, duplicate := p.receipts[key]; duplicate {
		p.receipts[key] = ""
	} else {
		p.receipts[key] = id
	}
	p.mu.Unlock()
	return func() { p.mu.Lock(); delete(p.receipts, key); p.mu.Unlock() }
}

func poolMAC(key string, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, []byte(key))
	for _, part := range parts {
		h.Write(part)
	}
	return h.Sum(nil)
}

// Accept only authenticated web CONNECT requests. Domain names are resolved
// on the sharing device, where dialWeb checks each IP before dialing it.
func readExitAddress(r io.Reader, key string, challenge []byte) (string, bool) {
	var packet [7 + 253 + sha256.Size]byte
	if _, err := io.ReadFull(r, packet[:5]); err != nil || packet[0] != 5 || packet[1] != 1 || packet[2] != 0 {
		return "", false
	}
	n := 10
	switch packet[3] {
	case 1:
	case 3:
		if packet[4] == 0 || packet[4] > 253 {
			return "", false
		}
		n = 7 + int(packet[4])
	default:
		return "", false
	}
	if _, err := io.ReadFull(r, packet[5:n+sha256.Size]); err != nil || !hmac.Equal(packet[n:n+sha256.Size], poolMAC(key, challenge, packet[:n])) {
		return "", false
	}
	host := ""
	if packet[3] == 1 {
		host = netip.AddrFrom4([4]byte(packet[4:8])).String()
	} else {
		host = strings.ToLower(string(packet[5 : n-2]))
	}
	addr := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(packet[n-2:n]))))
	return addr, validWeb(addr)
}

func (d *desktopSystem) serveExit(c net.Conn) {
	c.SetDeadline(time.Now().Add(7 * time.Second))
	var challenge [64]byte
	if _, err := io.ReadFull(c, challenge[:32]); err != nil {
		return
	}
	if _, err := rand.Read(challenge[32:]); err != nil {
		return
	}
	key := d.pool.secret
	if _, err := c.Write(append(challenge[32:], poolMAC(key, challenge[:])...)); err != nil {
		return
	}
	addr, ok := readExitAddress(c, key, challenge[:])
	if !ok {
		return
	}
	a := d.group
	x := a.traces.current().begin("shared", "", addr)
	if x != nil {
		x.row.ID = bridgeID(challenge[:32])
		x.row.Attempt = 1
	}
	sys := d.engine.state()
	if !sys.Online || sys.Mode != "pool" || !d.pool.ready(false) {
		if x != nil {
			x.finish("lease")
		}
		return
	}
	a.mu.Lock()
	exits := d.sharedLocked()
	a.mu.Unlock()
	site := siteKey(addr)
	e, m := a.pool.reserveFor(exits, map[string]bool{}, sys.Adaptive, site, 0, x)
	if m == nil {
		if x != nil {
			x.finish("unavailable")
		}
		return
	}
	x.selected(e)
	at := time.Now()
	out, err := guardedDial(e.peer, "egress", addr, e.guard, ipPlan{})
	x.dial(at, err)
	a.pool.outcome(m, site, 0, err)
	if err != nil {
		return
	}
	a.load.Active.Add(1)
	stream := &sharedStream{
		measuredConn: &measuredConn{Conn: out, laneID: e.key, total: a.load, lane: m, trace: x},
		downloads:    &d.engine.download, name: e.name,
	}
	defer stream.Close()
	if sys.nativeReceipt {
		defer d.pool.registerReceipt(bridgeID(challenge[:32]), e.key)()
	}
	if _, err = c.Write([]byte{1}); err != nil {
		if x != nil {
			x.row.Cause = "confirm-write"
			x.ended(err)
		}
		return
	}
	c.SetDeadline(time.Time{})
	bridgeTCP(c, stream)
	if !e.peer.IsClosed() {
		a.pool.sharedResult(m, site, stream.sent, stream.received)
	}
}

// One reader and one writer, joined by bridgeTCP before inspecting totals.
// Never replay a request after bytes have reached the exit.
type sharedStream struct {
	*measuredConn
	downloads      *transferManager
	name           string
	sent, received int64
}

func (s *sharedStream) Read(buf []byte) (int, error) {
	n, err := s.measuredConn.Read(buf)
	if n > 0 {
		s.received += int64(n)
		if totals := s.downloads.shared.Load(); totals != nil {
			totals.addShared(s.laneID, s.name, int64(n))
		}
	}
	return n, err
}
func (s *sharedStream) Write(buf []byte) (int, error) {
	n, err := s.measuredConn.Write(buf)
	s.sent += int64(n)
	return n, err
}

func (p *scheduler) sharedResult(m *metric, site uint64, sent, received int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if received > 0 {
		if m.sites.blocked[site].reason == "empty" {
			delete(m.sites.blocked, site)
		}
		m.noReplyUntil = time.Time{}
	} else if sent > 0 {
		now := p.clock()
		m.sites.record(now, site, "empty", 0)
		m.noReplies++
		m.noReplyUntil = m.sites.blocked[site].until
	}
}
