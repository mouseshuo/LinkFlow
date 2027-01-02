package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
)

var protected = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"),
}

func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, r := range protected {
		if r.Contains(ip) {
			return false
		}
	}
	return true
}
func webPort(s string) bool { return s == "80" || s == "443" || s == "8080" || s == "8443" }
func validHost(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") || strings.ContainsAny(s, ":/@#%[]") {
		return false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return public(a)
	}
	for _, suffix := range []string{".localhost", ".local", ".home", ".internal", ".lan", ".arpa", ".test", ".onion"} {
		if strings.HasSuffix(strings.ToLower(s), suffix) {
			return false
		}
	}
	for _, part := range strings.Split(s, ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	tld := s[strings.LastIndex(s, ".")+1:]
	if len(tld) < 2 {
		return false
	}
	for _, r := range tld {
		if r < '0' || r > '9' {
			return true
		}
	}
	return false
}
func validWeb(dest string) bool {
	host, port, err := net.SplitHostPort(dest)
	return err == nil && net.JoinHostPort(host, port) == dest && webPort(port) && validHost(host)
}
func validRouterURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.Is4() && ip.IsPrivate() && len(s) < 256 && (u.Port() == "" || webPort(u.Port()))
}
func normalizeDomains(in []string) ([]string, error) {
	if len(in) > 256 {
		return nil, errors.New("域名最多 256 行")
	}
	result := []string{}
	seen := map[string]bool{}
	for _, host := range in {
		v := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if v == "" || seen[v] {
			continue
		}
		if !validHost(v) {
			return nil, errors.New("请每行填写一个公网域名，不带协议、通配符或路径")
		}
		seen[v] = true
		result = append(result, v)
	}
	return result, nil
}
func matchDomain(address string, names []string) bool {
	host, _, _ := net.SplitHostPort(address)
	s := strings.ToLower(host)
	for _, v := range names {
		if s == v || strings.HasSuffix(s, "."+v) {
			return true
		}
	}
	return false
}
func dialWeb(parent context.Context, dest, local string) (net.Conn, error) {
	if !validWeb(dest) {
		return nil, errors.New("unsupported web destination")
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	host, port, _ := net.SplitHostPort(dest)
	ips := []netip.Addr{}
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = append(ips, ip)
	} else {
		var err error
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip4", host+".")
		if err != nil {
			return nil, lookupFailure(parent)
		}
	}
	if err := checkAnswers(ips); err != nil {
		return nil, err
	}
	dialer := net.Dialer{KeepAlive: 30 * time.Second, Timeout: 3500 * time.Millisecond}
	if local != "" {
		ip, err := netip.ParseAddr(local)
		if err != nil || !ip.Is4() {
			return nil, errors.New("bad local IP")
		}
		dialer.LocalAddr = &net.TCPAddr{IP: net.IP(ip.AsSlice())}
		if err = bindSource(&dialer, local); err != nil {
			return nil, err
		}
	}
	// Check the exact A record used for the socket, including after DNS resolution.
	for _, ip := range ips {
		ip = ip.Unmap()
		if !public(ip) {
			continue
		}
		c, err := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
	}
	return nil, errors.New("public IPv4 connection failed")
}

// Leave room for the negotiated length without spilling into a second TLS record.
const bridgeChunk = 16*1024 - 2

func closeWrite(c net.Conn) error {
	if w, ok := c.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	// Legacy yamux streams send FIN on Close and still permit reads.
	// A transport without half-close support must at least signal EOF.
	return c.Close()
}

func sessionDone(c net.Conn) <-chan struct{} {
	switch v := c.(type) {
	case *assignedConn:
		return sessionDone(v.Conn)
	case *authorizedConn:
		return sessionDone(v.Conn)
	case *forwardMeter:
		return sessionDone(v.Conn)
	case *sharedStream:
		return sessionDone(v.Conn)
	case *measuredConn:
		return sessionDone(v.Conn)
	case prefetched:
		return sessionDone(v.Conn)
	case interface{ Session() *yamux.Session }:
		return v.Session().CloseChan()
	}
	return nil
}

func bridgeTrace(c net.Conn) *traceSpan {
	switch v := c.(type) {
	case *authorizedConn:
		return bridgeTrace(v.Conn)
	case *forwardMeter:
		return bridgeTrace(v.Conn)
	case *sharedStream:
		return v.trace
	case *measuredConn:
		return v.trace
	}
	return nil
}

type bridgeResult struct {
	side string
	err  error
}

func (r bridgeResult) sessionCause(left, right <-chan struct{}) bridgeResult {
	var closed <-chan struct{}
	var name string
	switch r.side {
	case "downstream-read", "downstream-write":
		closed, name = left, "downstream-session"
	case "exit-read", "exit-write":
		closed, name = right, "exit-session"
	default:
		return r
	}
	select {
	case <-closed:
		return bridgeResult{side: name}
	default:
		return r
	}
}

func bridgeTCP(left, right net.Conn) {
	const idle, writeTimeout = 4 * time.Minute, 90 * time.Second
	span := bridgeTrace(right)
	if span != nil {
		// A half-close can close the measured socket before both pumps
		// return. Retain the row until the bridge has chosen its first cause.
		if span.ops.Add(1) == 1 {
			// Authorization was revoked before the bridge started.
			span.ops.Add(-1)
			span = nil
		} else {
			defer span.release()
		}
	}
	// Keep one monotonic activity clock. Avoid resetting a read deadline on
	// both sockets for every chunk of a one-way download.
	start := time.Now()
	var last atomic.Int64
	timer := time.NewTimer(idle)
	defer timer.Stop()
	done := make(chan bridgeResult, 2)
	pump := func(dst, src net.Conn, readSide, writeSide, halfClose string) bridgeResult {
		buf := make([]byte, bridgeChunk)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				now := time.Now()
				last.Store(int64(now.Sub(start)))
				dst.SetWriteDeadline(now.Add(writeTimeout))
				if sent, e := dst.Write(buf[:n]); e != nil {
					return bridgeResult{writeSide, e}
				} else if sent != n {
					return bridgeResult{writeSide, io.ErrShortWrite}
				}
				last.Store(int64(time.Since(start)))
			}
			if err == io.EOF {
				dst.SetWriteDeadline(time.Now().Add(writeTimeout))
				return bridgeResult{halfClose, closeWrite(dst)}
			}
			if err != nil {
				return bridgeResult{readSide, err}
			}
		}
	}
	leftDone, rightDone := sessionDone(left), sessionDone(right)
	go func() { done <- pump(left, right, "exit-read", "downstream-write", "downstream-half-close") }()
	go func() { done <- pump(right, left, "downstream-read", "exit-write", "exit-half-close") }()
	remaining := 2
	result := bridgeResult{side: "normal"}
	for remaining > 0 {
		select {
		case step := <-done:
			remaining--
			if step.err == nil {
				continue
			}
			result = step
		case <-timer.C:
			if wait := idle - (time.Since(start) - time.Duration(last.Load())); wait > 0 {
				timer.Reset(wait)
				continue
			}
			result.side = "idle"
		case <-leftDone:
			result.side = "downstream-session"
		case <-rightDone:
			result.side = "exit-session"
		}
		break
	}
	if span != nil {
		// Deadline errors from stopping the other pump are consequences.
		// Save the observed initiating event before generating any of them.
		result = result.sessionCause(leftDone, rightDone)
		span.row.Cause = result.side
		reason := "eof"
		if result.err != nil {
			reason = traceEnd(result.err)
		} else if result.side != "normal" {
			reason = result.side
		}
		span.end.Store(&reason)
		span.closeUS.CompareAndSwap(0, span.us()+1)
		span.publish()
	}
	// yamux Close alone won't interrupt a pending read after a local FIN.
	left.SetDeadline(time.Now())
	right.SetDeadline(time.Now())
	left.Close()
	right.Close()
	for range remaining {
		<-done
	}
}

type prefetched struct {
	net.Conn
	r io.Reader
}

func (c prefetched) Read(b []byte) (int, error) { return c.r.Read(b) }
func (c prefetched) CloseWrite() error          { return closeWrite(c.Conn) }
func (a *controller) proxyLoop(l net.Listener) {
	limit := make(chan struct{}, maxStreams)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		if !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() {
			c.Close()
			continue
		}
		select {
		case limit <- struct{}{}:
			go func() { defer func() { c.Close(); <-limit }(); a.inbound(c) }()
		default:
			c.Close()
		}
	}
}
func (a *controller) inbound(c net.Conn) {
	c.SetDeadline(time.Now().Add(14 * time.Second))
	lr := &io.LimitedReader{R: c, N: 64 * 1024}
	rd := bufio.NewReader(lr)
	first, err := rd.Peek(1)
	if err != nil {
		return
	}
	if first[0] == 5 {
		host, err := socksRequest(c, rd)
		if err != nil || !validWeb(host) {
			c.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		r, err := a.open(a.ctx, host)
		if err != nil {
			c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		defer r.Close()
		if _, err = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
			return
		}
		lr.N = 1 << 62
		c.SetDeadline(time.Time{})
		bridgeTCP(prefetched{c, rd}, r)
		return
	}
	req, err := http.ReadRequest(rd)
	if err != nil {
		return
	}
	reject := func(status int) {
		fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nConnection: close\r\nContent-Length: 0\r\n\r\n", status, http.StatusText(status))
	}
	if req.Method != "CONNECT" && req.Method != "GET" && req.Method != "HEAD" {
		reject(405)
		return
	}
	if req.ContentLength != 0 || len(req.TransferEncoding) != 0 || req.URL.User != nil || req.Header.Get("Upgrade") != "" {
		reject(400)
		return
	}
	host := req.Host
	if req.Method != "CONNECT" {
		if !req.URL.IsAbs() || req.URL.Scheme != "http" || req.Host != req.URL.Host {
			reject(400)
			return
		}
		if req.URL.Port() == "" {
			host = net.JoinHostPort(req.URL.Hostname(), "80")
		}
	}
	if !validWeb(host) {
		reject(403)
		return
	}
	r, err := a.open(a.ctx, host)
	if err != nil {
		reject(502)
		return
	}
	defer r.Close()
	if req.Method == "CONNECT" {
		if _, err = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		lr.N = 1 << 62
		c.SetDeadline(time.Time{})
		bridgeTCP(prefetched{c, rd}, r)
	} else {
		for _, field := range strings.Split(req.Header.Get("Connection"), ",") {
			req.Header.Del(strings.TrimSpace(field))
		}
		for _, field := range []string{"Connection", "Proxy-Authorization", "Proxy-Connection", "Proxy-Authenticate", "Keep-Alive", "TE", "Trailer", "Upgrade"} {
			req.Header.Del(field)
		}
		req.Close = true
		req.RequestURI = ""
		r.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if req.Write(r) != nil {
			reject(502)
			return
		}
		c.SetDeadline(time.Time{})
		buf := make([]byte, 16*1024)
		for {
			r.SetReadDeadline(time.Now().Add(2 * time.Minute))
			n, err := r.Read(buf)
			if n > 0 {
				c.SetWriteDeadline(time.Now().Add(60 * time.Second))
				if _, e := c.Write(buf[:n]); e != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
}
func socksRequest(c net.Conn, rd io.Reader) (string, error) {
	bad := errors.New("SOCKS5 requires a TCP web destination")
	read := func(n int) []byte {
		v := make([]byte, n)
		if _, err := io.ReadFull(rd, v); err != nil {
			return nil
		}
		return v
	}
	header := read(2)
	if len(header) != 2 || header[0] != 5 || header[1] == 0 {
		return "", bad
	}
	ok := false
	for _, method := range read(int(header[1])) {
		if method == 0 {
			ok = true
		}
	}
	if !ok {
		c.Write([]byte{5, 255})
		return "", bad
	}
	c.Write([]byte{5, 0})
	req := read(4)
	if len(req) != 4 || req[0] != 5 || req[1] != 1 || req[2] != 0 {
		return "", bad
	}
	var host string
	switch req[3] {
	case 1:
		b := read(4)
		if len(b) != 4 {
			return "", bad
		}
		host = net.IP(b).String()
	case 3:
		n := read(1)
		if len(n) != 1 || n[0] < 1 {
			return "", bad
		}
		host = strings.TrimSuffix(string(read(int(n[0]))), ".")
	default:
		return "", bad
	}
	b := read(2)
	if len(b) != 2 {
		return "", bad
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(b)))), nil
}
func sourceIndex(ip string) (int, error) {
	for _, c := range networkCards() {
		if c.Address == ip {
			n, e := net.InterfaceByName(c.Name)
			if e == nil {
				return n.Index, nil
			}
		}
	}
	return 0, errors.New("所选网卡暂不可用")
}
