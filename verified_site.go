package main

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/segments"
)

// This state belongs to a single opt-in file transfer. No system-wide DNS
// setting changes and no third-party DNS service is queried. Keep the URL,
// request headers and TLS verification on the downloading device.
type verifiedSite struct {
	mu              sync.Mutex
	dest, ip        string
	until           time.Time
	trial, revision uint64
}

type ipPlan struct {
	dest, ip        string
	trial, revision uint64
	used            *atomic.Bool
}

type ipPlanKey struct{}

func publicV4(s string) bool {
	ip, err := netip.ParseAddr(s)
	return err == nil && ip.Is4() && public(ip)
}

func tlsAddress(host, port string) string {
	if port == "" {
		port = "443"
	}
	if port != "443" && port != "8443" || !validHost(host) {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	return net.JoinHostPort(strings.ToLower(host), port)
}

func (v *verifiedSite) plan(r *http.Request, now time.Time) ipPlan {
	if v == nil || r.URL.Scheme != "https" || r.Method != http.MethodGet || r.Header.Get("Range") == "" {
		return ipPlan{}
	}
	probe := r.Header.Get("If-Range") == "" && r.Header.Get("Range") == "bytes=0-0"
	// Probe attempts are sequential. A previous 206 may have ended before
	// delivering its byte. Never carry its IP into a retry or redirect.
	if probe {
		v.clear()
	}
	dest := tlsAddress(r.URL.Hostname(), r.URL.Port())
	if dest == "" {
		return ipPlan{}
	}
	if probe {
		return ipPlan{dest: dest}
	}
	if !segments.MatchesProbe(r) {
		return ipPlan{}
	}
	return v.match(dest, now)
}
func (v *verifiedSite) match(dest string, now time.Time) ipPlan {
	v.mu.Lock()
	defer v.mu.Unlock()
	p := ipPlan{dest: dest}
	if v.dest == dest && v.ip != "" && now.Before(v.until) {
		p.ip, p.trial, p.revision, p.used = v.ip, v.trial, v.revision, &atomic.Bool{}
	}
	return p
}
func (v *verifiedSite) observe(p ipPlan, res *http.Response, info addressInfo, now time.Time) {
	if v == nil || p.dest == "" || res == nil || res.StatusCode != http.StatusPartialContent ||
		res.TLS == nil || !res.TLS.HandshakeComplete || len(res.TLS.VerifiedChains) == 0 ||
		!publicV4(info.ip) || info.reused {
		return
	}
	host, _, err := net.SplitHostPort(p.dest)
	if err != nil || !strings.EqualFold(res.TLS.ServerName, host) {
		return
	}
	v.mu.Lock()
	// A per-file scheduling label, never used for authentication.
	if v.dest != p.dest || v.ip != info.ip {
		v.trial = rand.Uint64() | 1
	}
	v.revision++
	v.dest, v.ip, v.until = p.dest, info.ip, now.Add(90*time.Second)
	v.mu.Unlock()
}

func (v *verifiedSite) fail(p ipPlan) {
	if p.used == nil || !p.used.Load() {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.revision == p.revision && v.ip == p.ip {
		v.revision++
		v.ip, v.until = "", time.Time{}
	}
}

func (v *verifiedSite) clear() {
	v.mu.Lock()
	v.revision++
	v.trial = 0
	v.dest, v.ip, v.until = "", "", time.Time{}
	v.mu.Unlock()
}

func (p ipPlan) validFor(dest string) bool {
	return p.dest != "" && strings.EqualFold(p.dest, dest)
}

func planFor(ctx context.Context, dest string) ipPlan {
	p, _ := ctx.Value(ipPlanKey{}).(ipPlan)
	if !p.validFor(dest) {
		return ipPlan{}
	}
	return p
}

// An older peer simply ignores these optional fields. Check at both hops:
// neither the coordinator nor an exit ever dials a private or reserved IP.
func incomingPlan(w wire) ipPlan {
	if !w.AskAddress {
		return ipPlan{}
	}
	host, port, err := net.SplitHostPort(w.Address)
	if err != nil {
		return ipPlan{}
	}
	dest := tlsAddress(host, port)
	if dest == "" || (w.PublicIP != "" && !publicV4(w.PublicIP)) {
		return ipPlan{}
	}
	if w.PublicIP == "" {
		return ipPlan{dest: dest}
	}
	return ipPlan{dest: dest, ip: w.PublicIP, trial: w.FileTrial}
}

type addressInfo struct {
	ip     string
	reused bool
}

func fileAddress(c net.Conn) addressInfo {
	for {
		switch t := c.(type) {
		case *authorizedConn:
			c = t.Conn
		case *forwardMeter:
			c = t.Conn
		case *tls.Conn:
			c = t.NetConn()
		case *measuredConn:
			c = t.Conn
		case *assignedConn:
			return t.address
		case *net.TCPConn:
			// Do not fall through to a yamux stream's RemoteAddr, which
			// describes the relay instead of the web server.
			if endpoint, ok := t.RemoteAddr().(*net.TCPAddr); ok {
				if ip := endpoint.AddrPort().Addr().Unmap(); public(ip) {
					return addressInfo{ip: ip.String()}
				}
			}
			return addressInfo{}
		default:
			return addressInfo{}
		}
	}
}

func (a *controller) dialExit(ctx context.Context, dest, source string) (net.Conn, error) {
	c, err := a.dial(ctx, dest, source)
	if !errors.Is(err, errVirtualDNS) || ctx.Err() != nil {
		return c, err
	}
	p := planFor(ctx, dest)
	if !publicV4(p.ip) {
		return nil, err
	}
	host, port, e := net.SplitHostPort(dest)
	if e != nil || tlsAddress(host, port) == "" {
		return nil, err
	}
	// Retry only the socket address. The caller still sends the original
	// Host and SNI and performs the normal certificate and file checks.
	c, e = a.dial(ctx, net.JoinHostPort(p.ip, port), source)
	if e != nil {
		return nil, errVirtualDNS
	}
	return &assignedConn{Conn: c, address: addressInfo{ip: p.ip, reused: true}}, nil
}
