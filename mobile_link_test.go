package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestMobileTLSFallback(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	wait := make(chan struct{})
	dial := func(ctx context.Context, target string) (net.Conn, error) {
		switch target {
		case "192.0.2.1:8443":
			defer close(wait)
			<-ctx.Done() // TCP connected but TLS never finished.
			return nil, ctx.Err()
		case "[2001:db8::1]:8443":
			c, other := net.Pipe()
			other.Close()
			return c, nil
		default:
			t.Errorf("unexpected target %s", target)
			return nil, net.ErrClosed
		}
	}
	ips := []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")}
	c, err := raceMobileTLS(ctx, ips, dial)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case <-wait:
	case <-ctx.Done():
		t.Fatal("losing connection not cancelled")
	}
	if _, err := raceMobileTLS(ctx, ips[:1], dial); err == nil || !strings.Contains(mobileAccessError(err).Error(), "域名") {
		t.Fatal("missing DNS diagnostic", err)
	}
}

func TestMobileEndpointsRestricted(t *testing.T) {
	for _, v := range []string{"127.0.0.1:8443", "host.net:8443", "h.t.ts.net:443", "h.t.ts.net:8443/", "-h.t.ts.net:8443", "h.t.ts.net@evil:8443", "h.t.ts.net.example:8443", "h.t.ts.net:8443\n"} {
		if mobileEndpoint(v) {
			t.Fatal(v)
		}
	}
	if !mobileEndpoint("my-pc.tail-test.ts.net:8443") {
		t.Fatal("valid mobile address rejected")
	}
	if validEndpoint("my-pc.tail-test.ts.net:8443") {
		t.Fatal("private endpoint policy relaxed")
	}
}

func TestMobilePairingAndReconnect(t *testing.T) {
	host := testApp(t, "Desk")
	guest := testApp(t, "Mobile")
	addr := "desk.testnet.ts.net:8443"
	// Simulate the TLS terminator entirely on loopback, with a separate
	// certificate. No user account, public port, or external DNS is used.
	outer := testApp(t, "TLS terminator")
	server, err := outer.cfg.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	client, err := clientTLS(outer.cfg.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	host.mobile.start = func(ctx context.Context) (*mobileEntry, error) {
		l, err := tls.Listen("tcp4", "127.0.0.1:0", server)
		if err != nil {
			return nil, err
		}
		return &mobileEntry{l, addr, func() {}}, nil
	}
	guest.mobileDial = func(ctx context.Context, dest string, config *tls.Config) (net.Conn, error) {
		if dest != addr || config.ServerName != "desk.testnet.ts.net" || config.InsecureSkipVerify {
			t.Error("bad outer TLS settings")
		}
		host.mu.Lock()
		e := host.mobile.entry
		host.mu.Unlock()
		if e == nil {
			return nil, net.ErrClosed
		}
		dialer := tls.Dialer{Config: client}
		return dialer.DialContext(ctx, "tcp4", e.Addr().String())
	}
	primary := freeAddress(t)
	ok(t, host, command{Op: "invite", Address: primary})
	reject(t, host, command{Op: "invite", Mobile: true})
	if host.mobile.entry != nil {
		t.Fatal("opened without confirmation")
	}
	invite := command{Op: "invite", Mobile: true, Allow: true}
	ok(t, host, invite)
	ok(t, host, command{Op: "cancel-invite"})
	if host.mobile.entry != nil {
		t.Fatal("revoked listener remained open")
	}
	code := ok(t, host, invite)
	qrGroupVerifyPNG(t, qrCode(code))
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, mobilePrefix))
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	reject(t, guest, command{Op: "join", Invite: mobilePrefix + base64.RawURLEncoding.EncodeToString(raw)})
	ok(t, guest, command{Op: "join", Invite: code})
	if _, err := guest.decodeMobile(code); err == nil {
		t.Fatal("reused invitation")
	}
	cfg, err := readConfig(guest.dir, "", 0)
	if err != nil || cfg.Parent.Address != addr || cfg.Parent.Manage || cfg.Share {
		t.Fatal("invalid persisted registration", err)
	}
	runTestApp(t, guest)
	eventually(t, func() bool { return guest.state().Online })
	ok(t, host, command{Op: "mobile-pause"})
	eventually(t, func() bool { return !guest.state().Online })
	if host.state().Listen != primary || host.mobile.entry != nil {
		t.Fatal("pause affected private listener")
	}
	ok(t, host, command{Op: "mobile-pause", Allow: true})
	eventually(t, func() bool { return guest.state().Online })
	ok(t, host, command{Op: "forget", ID: cfg.Local.ID})
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.mobile.entry != nil {
		t.Fatal("last member removed, mobile listener retained")
	}
}

func TestMobileExpiry(t *testing.T) {
	h := testApp(t, "Desk")
	h.mobile.start = func(context.Context) (*mobileEntry, error) {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		return &mobileEntry{l, "desk.tail-test.ts.net:8443", func() {}}, e
	}
	ok(t, h, command{Op: "invite", Address: freeAddress(t)})
	ok(t, h, command{Op: "invite", Mobile: true, Allow: true})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.invitation.Expiry = time.Now().Add(-time.Second)
	h.maintainMobileLocked()
	if h.mobile.entry != nil {
		t.Fatal("expired entry still open")
	}
}
