package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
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
	return outer.DialContext(ctx, "tcp", addr)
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
