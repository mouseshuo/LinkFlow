package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

const discoveryPrefix = "LinkFlow/1 "

var groupAddr = &net.UDPAddr{IP: net.IPv4(239, 255, 78, 92), Port: 19468}

const preface = "LF-PUBLIC/1\n"

// Only a live invitation exposes the certificate. The QR code pins it.
func (a *controller) acceptProtocol(l net.Listener, c net.Conn, tc *tls.Config) {
	c.SetDeadline(time.Now().Add(4 * time.Second))
	r := bufio.NewReaderSize(c, 1024)
	header, err := r.Peek(1)
	if err != nil {
		c.Close()
		return
	}
	if header[0] == 0x16 {
		a.handshake(l, tls.Server(prefetched{c, r}, tc))
		return
	}
	defer c.Close()
	if header[0] != 'L' {
		return
	}
	in := make([]byte, len(preface))
	if _, err = io.ReadFull(r, in); err != nil || string(in) != preface {
		return
	}
	a.mu.Lock()
	ok := a.listenerLocked(l) && a.invitation.Address == l.Addr().String() && time.Now().Before(a.invitation.Expiry)
	cert := a.cfg.Certificate
	a.mu.Unlock()
	if ok {
		_ = frame(c, wire{Kind: "public", Key: base64.RawStdEncoding.EncodeToString(cert)})
	}
}
func (a *controller) queryCertificate(addr string) (inviteCode, error) {
	var result inviteCode
	if !validEndpoint(addr) && !mobileEndpoint(addr) {
		return result, errors.New("组地址无效")
	}
	timeout := 7 * time.Second
	if mobileEndpoint(addr) {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(a.ctx, timeout)
	defer cancel()
	c, err := a.dialPeer(ctx, addr)
	failure := errors.New("主机没有返回有效邀请，请检查连接码是否过期、已用或已撤销，再重新生成")
	if err != nil {
		if mobileEndpoint(addr) {
			return result, mobileAccessError(err)
		}
		ep, _ := netip.ParseAddrPort(addr)
		if cgnat.Contains(ep.Addr()) {
			return result, errors.New("无法连接 " + addr + "。这是专网地址。手机用 5G 时，请在主机「添加设备」中生成 Wi-Fi / 5G 跨网码，或先连接同一虚拟专网。")
		}
		return result, errors.New("这是局域网码，无法连接 " + addr + "。使用 5G 时请扫主机「设备组 → Wi-Fi / 5G 跨网码」，或连接主机所在的 Wi-Fi 后重试。")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err = io.WriteString(c, preface); err != nil {
		return result, failure
	}
	pub, err := readFrame(c, 4096)
	if err != nil || pub.Kind != "public" {
		return result, failure
	}
	cert, err := base64.RawStdEncoding.DecodeString(pub.Key)
	if err != nil {
		return result, failure
	}
	if _, err := clientTLS(cert); err != nil {
		return result, err
	}
	result.Address = addr
	result.Certificate = cert
	return result, nil
}
func (a *controller) discoveryLocked() {
	if a.beacon != nil {
		a.beacon.Close()
		a.beacon = nil
	}
	if a.hub == nil {
		return
	}
	ep := a.hub.Addr().(*net.TCPAddr).AddrPort()
	if !ep.Addr().IsPrivate() {
		return
	}
	scope := a.cfg.ListenScope
	iface, err := net.InterfaceByName(scope.Interface)
	if err != nil {
		return
	}
	ips, _ := iface.Addrs()
	var subnet netip.Prefix
	for _, i := range ips {
		if p, e := netip.ParsePrefix(i.String()); e == nil && p.Addr() == ep.Addr() {
			subnet = p.Masked()
			break
		}
	}
	observed := interfaceScope(*iface)
	observed.Subnet = subnet
	if !subnet.IsValid() || scope.Subnet.IsValid() && scope != observed {
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", iface, groupAddr)
	if err != nil {
		a.eventLocked("配对", "局域网发现暂不可用，已配对设备仍可按原地址重连。")
		return
	}
	a.beacon = conn
	name := a.cfg.Local.ID
	go func() {
		var data [200]byte
		for {
			n, from, e := conn.ReadFromUDP(data[:])
			if e != nil {
				return
			}
			ip := from.AddrPort().Addr().Unmap()
			if !ip.IsPrivate() || !subnet.Contains(ip) {
				continue
			}
			message := string(data[:n])
			if !strings.HasPrefix(message, discoveryPrefix) {
				continue
			}
			nonce, hash, ok := strings.Cut(strings.TrimPrefix(message, discoveryPrefix), " ")
			if !ok || len(nonce) != 22 || !equalKey(digest(name+" "+nonce), hash) {
				continue
			}
			_, _ = conn.WriteToUDP([]byte(discoveryPrefix+nonce+" "+ep.String()), from)
		}
	}()
}

// Repeated responses from one host must not crowd a conflicting response
// out of a bounded queue. Never choose by arrival order.
type discoveryAnswers struct {
	mu       sync.Mutex
	address  string
	conflict bool
}

func (r *discoveryAnswers) add(addr string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.address != "" && r.address != addr {
		r.conflict = true
	}
	r.address = addr
}

func (r *discoveryAnswers) result() (string, error) {
	if r.conflict {
		return "", errors.New("主机地址存在冲突，请确认网络或重新配对")
	}
	if r.address == "" {
		return "", errors.New("未发现本组主机，请确认网络互通。")
	}
	return r.address, nil
}

func findHost(ctx context.Context, name string) (string, error) {
	nonce := randText(16)
	head := discoveryPrefix + nonce + " "
	msg := []byte(head + digest(name+" "+nonce))
	var answers discoveryAnswers
	var wg sync.WaitGroup
	for _, card := range localIPv4() {
		if ip, e := netip.ParseAddr(card.Address); e != nil || !ip.IsPrivate() {
			continue
		}
		wg.Add(1)
		go func(card localAddress) {
			defer wg.Done()
			iface, e := net.InterfaceByName(card.Name)
			if e != nil {
				return
			}
			sock, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(card.Address)})
			if e != nil {
				return
			}
			defer sock.Close()
			p := ipv4.NewPacketConn(sock)
			if p.SetMulticastInterface(iface) != nil || p.SetMulticastTTL(1) != nil {
				return
			}
			for i := 0; i < 2 && ctx.Err() == nil; i++ {
				if _, e = sock.WriteToUDP(msg, groupAddr); e != nil {
					return
				}
				sock.SetReadDeadline(time.Now().Add(580 * time.Millisecond))
				var buf [192]byte
				for {
					n, src, e := sock.ReadFromUDP(buf[:])
					if e != nil {
						break
					}
					ans := string(buf[:n])
					addr, ok := strings.CutPrefix(ans, head)
					if !ok || !validEndpoint(addr) {
						continue
					}
					ip := src.AddrPort().Addr().Unmap()
					ep, _ := netip.ParseAddrPort(addr)
					if !ip.IsPrivate() || ep.Addr() != ip || card.scope.Subnet.IsValid() && !card.scope.Subnet.Contains(ip) {
						continue
					}
					answers.add(addr)
				}
			}
		}(card)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return answers.result()
}
