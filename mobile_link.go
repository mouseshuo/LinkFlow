package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
)

const mobilePrefix = "lfc2."
const mobilePort = "8443"
const dnsLabel = "[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"

var mobileHost = regexp.MustCompile("^" + dnsLabel + "[.]" + dnsLabel + "[.]ts[.]net:" + mobilePort + "$")

func mobileEndpoint(addr string) bool { return mobileHost.MatchString(addr) }

func mobileInvite(addr, key string, cert []byte) string {
	pin := sha256.Sum256(cert)
	secret, _ := base64.RawURLEncoding.DecodeString(key)
	payload := append(pin[:], secret...)
	return mobilePrefix + base64.RawURLEncoding.EncodeToString(append(payload, addr...))
}
func (a *controller) decodeMobile(code string) (inviteCode, error) {
	bad := errors.New("跨网连接码无效，请重新扫描")
	if len(code) > 300 {
		return inviteCode{}, bad
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(code, mobilePrefix))
	if err != nil || len(raw) <= 64 || !mobileEndpoint(string(raw[64:])) {
		return inviteCode{}, bad
	}
	inv, err := a.queryCertificate(string(raw[64:]))
	if err != nil {
		return inviteCode{}, err
	}
	pin := sha256.Sum256(inv.Certificate)
	if subtle.ConstantTimeCompare(raw[:32], pin[:]) != 1 {
		return inviteCode{}, errors.New("跨网主机身份不匹配，已停止连接")
	}
	inv.Token = base64.RawURLEncoding.EncodeToString(raw[32:64])
	return inv, nil
}

// Verify the public TLS endpoint with system roots. The existing inner
// LinkFlow TLS connection still authenticates the QR-pinned host certificate.
func (a *controller) dialPeer(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	if validEndpoint(addr) {
		return d.DialContext(ctx, "tcp4", addr)
	}
	if !mobileEndpoint(addr) {
		return nil, errors.New("连接地址无效")
	}
	host, _, _ := net.SplitHostPort(addr)
	outer := tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	if a.mobileDial != nil {
		return a.mobileDial(ctx, addr, outer.Config)
	}
	// TCP success alone doesn't mean a relay can complete TLS. Give the
	// other address family a chance even if the first TCP socket connected.
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	return raceMobileTLS(ctx, ips, func(ctx context.Context, target string) (net.Conn, error) {
		return outer.DialContext(ctx, "tcp", target)
	})
}

func raceMobileTLS(parent context.Context, ips []netip.Addr, dial func(context.Context, string) (net.Conn, error)) (net.Conn, error) {
	var v4, v6 []netip.Addr
	seen := make(map[netip.Addr]bool)
	for _, ip := range ips {
		ip = ip.Unmap()
		if seen[ip] || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
			continue
		}
		seen[ip] = true
		if ip.Is4() {
			v4 = append(v4, ip)
		} else {
			v6 = append(v6, ip)
		}
	}
	var targets []string
	for i := 0; i < 4; i++ {
		for _, family := range [][]netip.Addr{v4, v6} {
			if i < len(family) {
				targets = append(targets, net.JoinHostPort(family[i].String(), mobilePort))
			}
		}
	}
	if len(targets) == 0 {
		return nil, &net.DNSError{Err: "no usable address", IsNotFound: true}
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	type result struct {
		conn net.Conn
		err  error
	}
	results := make(chan result)
	for i, target := range targets {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(i) * 350 * time.Millisecond):
			}
			conn, err := dial(ctx, target)
			select {
			case results <- result{conn, err}:
			case <-ctx.Done():
				if conn != nil {
					conn.Close()
				}
			}
		}()
	}
	var first error
	for range targets {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-results:
			if r.err == nil {
				return r.conn, nil
			}
			if first == nil {
				first = r.err
			}
		}
	}
	return nil, first
}

// Only pre-authentication failures may be retried. A lost response after
// sending a one-use pairing credential must never replay the join request.
type mobileUnavailable struct{ error }

func mobileAccessError(err error) error {
	var dns *net.DNSError
	var verify *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var ne net.Error
	switch {
	case errors.As(err, &dns):
		return mobileUnavailable{errors.New("无法解析跨网域名。首次开启后请保持主机入口打开，等几分钟再用同一个码重试")}
	case errors.As(err, &verify), errors.As(err, &authority):
		return errors.New("跨网服务证书验证失败。请检查系统时间和网络，未发送连接码")
	case errors.As(err, &ne) && ne.Timeout():
		return mobileUnavailable{errors.New("连接跨网入口 8443 超时。请确认主机未暂停跨网连接，切换 Wi-Fi 或移动数据后重试")}
	default:
		return mobileUnavailable{errors.New("未能与跨网入口建立安全连接。请保持主机入口开启，检查手机代理或切换网络后重试")}
	}
}

type mobileEntry struct {
	net.Listener
	addr   string
	cancel context.CancelFunc
}
type mobileService struct {
	sync.Mutex
	start    func(context.Context) (*mobileEntry, error)
	entry    *mobileEntry // guarded by controller.mu
	starting int
	next     time.Time
}

var startMobileEntry func(context.Context) (*mobileEntry, error)

func (a *controller) hasMobileLocked() bool {
	for _, m := range a.cfg.Members {
		if m.Mobile {
			return true
		}
	}
	return false
}
func (a *controller) mobileListenerLocked(l net.Listener) bool {
	return a.mobile.entry != nil && a.mobile.entry.Listener == l
}
func (a *controller) stopMobileLocked() {
	if e := a.mobile.entry; e != nil {
		a.mobile.entry = nil
		e.cancel()
		e.Close()
		if a.invitation.Address == e.Addr().String() {
			a.invitation = invitation{}
		}
	}
}
func (a *controller) mobileActiveLocked() bool {
	e := a.mobile.entry
	return e != nil && a.invitation.Address == e.Addr().String() && time.Now().Before(a.invitation.Expiry)
}
func (a *controller) maintainMobileLocked() {
	if a.ctx.Err() != nil || a.cfg.Parent != nil || a.cfg.Listen == "" || a.cfg.MobilePaused || a.mobile.start == nil {
		a.stopMobileLocked()
		return
	}
	if a.mobile.starting > 0 {
		return
	}
	if !a.hasMobileLocked() {
		if !a.mobileActiveLocked() {
			a.stopMobileLocked()
		}
		return
	}
	if a.mobile.entry == nil && time.Now().After(a.mobile.next) {
		a.mobile.next = time.Now().Add(45 * time.Second)
		go func() {
			if err := a.ensureMobile(false); err != nil {
				a.mu.Lock()
				if !a.cfg.MobilePaused && a.hasMobileLocked() && (len(a.log) == 0 || a.log[0].Message != err.Error()) {
					a.eventLocked("跨网", err.Error())
				}
				a.mu.Unlock()
			}
		}()
	}
}

// Provider startup may take seconds. Never hold the controller lock across it.
func (a *controller) ensureMobile(explicit bool) error {
	a.mobile.Lock()
	defer a.mobile.Unlock()
	a.mu.Lock()
	if a.mobile.entry != nil {
		a.mu.Unlock()
		return nil
	}
	if (!explicit && !a.hasMobileLocked()) || a.mobile.start == nil || a.cfg.Listen == "" || a.cfg.Parent != nil || a.cfg.MobilePaused || a.ctx.Err() != nil {
		a.mu.Unlock()
		return errors.New("请先在支持跨网连接的 Windows 主机上开启设备组")
	}
	tc, err := a.cfg.serverTLS()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	e, err := a.mobile.start(a.ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if (!explicit && !a.hasMobileLocked()) || a.ctx.Err() != nil || a.cfg.Listen == "" || a.cfg.Parent != nil || a.cfg.MobilePaused {
		e.cancel()
		e.Close()
		return errors.New("跨网连接已关闭")
	}
	a.mobile.entry = e
	go a.acceptPeers(e.Listener, tc)
	return nil
}

func (a *controller) pauseMobile(pause bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent != nil || a.cfg.Listen == "" || a.mobile.start == nil {
		return errors.New("请在组主机上操作")
	}
	cfg := a.cfg.copy()
	cfg.MobilePaused = pause
	if err := a.updateLocked(cfg); err != nil {
		return err
	}
	if pause {
		a.stopMobileLocked()
		for id, p := range a.peers {
			if a.cfg.Members[id].Mobile {
				go p.session.Close()
			}
		}
	} else {
		a.mobile.next = time.Time{}
		a.maintainMobileLocked()
	}
	a.notify()
	return nil
}
