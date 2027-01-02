package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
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
			a.fallbackLocked("主机调度已变化，已收回设备接入")
			a.notify()
		}
		a.mu.Unlock()
	}
	if !sys.Online || sys.Mode != "pool" {
		return
	}
	base := 0
	for _, l := range sys.Lanes {
		if l.Available {
			base++
		}
	}
	a.mu.Lock()
	count := len(d.sharedLocked())
	lend := a.mode == "pool" && a.target != a.cfg.Local.ID && a.pending == ""
	a.mu.Unlock()
	flag := 0
	if lend {
		flag = 1
	}
	ctx, cancel := context.WithTimeout(a.ctx, 2500*time.Millisecond)
	defer cancel()
	socket, err := d.poolSocket(ctx, fmt.Sprintf("group|%d|%s|%d|%d|%d", p.listener.Addr().(*net.TCPAddr).Port, p.secret, count, max(1, base), flag))
	if err == nil {
		defer socket.Close()
		var response [3]byte
		_, readErr := io.ReadFull(socket, response[:])
		if readErr == nil && string(response[:]) == "ok\n" {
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
		a.fallbackLocked("系统调度连接中断，已切回主机")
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
	if !d.pool.ready(true) {
		d.pool.changes.Lock()
		d.renewPool()
		d.pool.changes.Unlock()
		if !d.pool.ready(true) {
			return nil, errors.New("系统调度尚未就绪")
		}
	}
	socket, err := d.poolSocket(ctx, "group-open|"+d.pool.secret+"|"+ip+"|"+port)
	if err != nil {
		return nil, err
	}
	var ack [10]byte
	if _, err = io.ReadFull(socket, ack[:]); err != nil || ack[0] != 5 || ack[1] != 0 || ack[3] != 1 {
		socket.Close()
		return nil, errors.New("系统出口连接失败")
	}
	socket.SetDeadline(time.Time{})
	return &assignedConn{Conn: socket, laneID: "system", address: addressInfo{ip: ip}}, nil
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
	sys := d.engine.state()
	if !sys.Online || sys.Mode != "pool" || !d.pool.ready(false) {
		return
	}
	a.mu.Lock()
	exits := d.sharedLocked()
	a.mu.Unlock()
	site := siteKey(addr)
	e, m := a.pool.reserve(exits, map[string]bool{}, sys.Adaptive, site, 0)
	if m == nil {
		return
	}
	out, err := guardedDial(e.peer, "egress", addr, e.guard, ipPlan{})
	a.pool.outcome(m, site, 0, err)
	if err != nil {
		return
	}
	a.load.Active.Add(1)
	stream := &measuredConn{Conn: out, laneID: e.key, total: a.load, lane: m}
	defer stream.Close()
	if _, err = c.Write([]byte{1}); err != nil {
		return
	}
	c.SetDeadline(time.Time{})
	bridgeTCP(c, stream)
}
