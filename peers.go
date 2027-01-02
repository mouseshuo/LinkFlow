package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

type wire struct {
	Usage                                  *usageMessage   `json:",omitempty"`
	Receiver                               *receiverReport `json:",omitempty"`
	FileTrial                              uint64          `json:",omitempty"`
	AskAddress, Reused                     bool            `json:",omitempty"`
	PublicIP                               string          `json:",omitempty"`
	Exit                                   string          `json:",omitempty"`
	Ack                                    uint64          `json:",omitempty"`
	Settling, Gateway                      bool
	LAN                                    []string `json:",omitempty"`
	UsageSkip                              []string `json:",omitempty"`
	SkipAck                                string   `json:",omitempty"`
	Framed                                 bool     `json:",omitempty"`
	IsClassic                              bool
	Kind, Key, Address, Status, Error      string
	Who                                    identity
	OK, Manage, Share, Ready, Active, Want bool
	RTT                                    int64
	Cmd                                    *command
	State                                  *snapshot
}
type inviteCode struct {
	Address, Token string
	Certificate    []byte
}

const prefix = "linkflow1."

func parseInvite(code string) (inviteCode, error) {
	var i inviteCode
	code = strings.TrimSpace(code)
	if len(code) > 4096 || !strings.HasPrefix(code, prefix) {
		return i, errors.New("请完整粘贴邀请代码")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, prefix))
	if err != nil || json.Unmarshal(b, &i) != nil || len(i.Token) != 43 || !validEndpoint(i.Address) {
		return i, errors.New("邀请代码格式无效")
	}
	if _, err = clientTLS(i.Certificate); err != nil {
		return i, err
	}
	return i, nil
}
func frame(w io.Writer, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(payload) > 384*1024 {
		return errors.New("message too large")
	}
	buf := make([]byte, len(payload)+4)
	binary.BigEndian.PutUint32(buf, uint32(len(payload)))
	copy(buf[4:], payload)
	n, err := w.Write(buf)
	if err == nil && n != len(buf) {
		return io.ErrShortWrite
	}
	return err
}
func readFrame(r io.Reader, limit int) (wire, error) {
	var w wire
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return w, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > uint32(limit) {
		return w, errors.New("message size out of range")
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return w, err
	}
	if err := json.Unmarshal(p, &w); err != nil {
		return w, err
	}
	return w, nil
}
func muxSettings() *yamux.Config {
	opt := yamux.DefaultConfig()
	opt.LogOutput = io.Discard
	opt.KeepAliveInterval = 8 * time.Second
	opt.ConnectionWriteTimeout = 12 * time.Second
	opt.StreamOpenTimeout = 7 * time.Second
	opt.StreamCloseTimeout = 8 * time.Second
	opt.MaxStreamWindowSize = 1024 * 1024
	if platformName() == "OpenWrt" {
		opt.MaxStreamWindowSize = 256 * 1024
	}
	return opt
}

// yamux starts a fixed reset timer on FIN, even while the peer is still
// sending. Negotiate a two-byte length per data chunk (zero = write EOF)
// so FIN is only needed at teardown. Keep the yamux timer for abandoned
// streams, including rejected requests and peers that never return FIN.
type framedStream struct {
	*yamux.Stream
	readMu, writeMu   sync.Mutex
	reader            *bufio.Reader
	remaining         int
	readEOF, writeEOF bool
	packet            []byte
}

func dataStream(s *yamux.Stream, framed bool) net.Conn {
	if framed {
		return &framedStream{Stream: s, reader: bufio.NewReaderSize(s, bridgeChunk+2)}
	}
	return s
}

func (s *framedStream) Read(b []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if s.readEOF {
		return 0, io.EOF
	}
	if len(b) == 0 {
		return 0, nil
	}
	if s.remaining == 0 {
		header, err := s.reader.Peek(2)
		if err == io.EOF {
			return 0, io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, err
		}
		s.remaining = int(binary.BigEndian.Uint16(header))
		s.reader.Discard(2)
		if s.remaining == 0 {
			s.readEOF = true
			return 0, io.EOF
		}
	}
	n, err := s.reader.Read(b[:min(len(b), s.remaining)])
	s.remaining -= n
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (s *framedStream) Write(b []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeEOF {
		return 0, net.ErrClosed
	}
	if s.packet == nil {
		s.packet = make([]byte, bridgeChunk+2)
	}
	sent := 0
	for len(b) > 0 {
		n := copy(s.packet[2:], b)
		binary.BigEndian.PutUint16(s.packet, uint16(n))
		// One yamux write for both the header and its payload.
		w, err := s.Stream.Write(s.packet[:n+2])
		sent += max(0, w-2)
		if err != nil {
			return sent, err
		}
		b = b[n:]
	}
	return sent, nil
}

func (s *framedStream) CloseWrite() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeEOF {
		return nil
	}
	s.writeEOF = true
	_, err := s.Stream.Write([]byte{0, 0})
	return err
}

func (a *controller) listenLocked(addr string) error {
	if addr == a.cfg.Listen {
		return a.bindHostLocked(addr, a.cfg.ListenScope)
	}
	if a.cfg.Listen != "" && len(a.cfg.Members) > 0 {
		return errors.New("已有设备记住了原地址。请使用「更换主机地址」确认变更。")
	}
	return a.bindHostLocked(addr, listenScope{})
}
func (a *controller) invite(cmd command) (string, error) {
	if cmd.Mobile {
		if !cmd.Allow {
			return "", errors.New("请确认允许开启跨网入口")
		}
		a.mu.Lock()
		if len(a.cfg.Members) >= deviceLimit {
			a.mu.Unlock()
			return "", errors.New("设备数量已到上限")
		}
		a.mobile.starting++
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.mobile.starting--; a.maintainMobileLocked(); a.mu.Unlock() }()
		if err := a.ensureMobile(true); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent != nil {
		return "", errors.New("已加入设备组，请到主机创建邀请")
	}
	if len(a.cfg.Members) >= deviceLimit {
		return "", errors.New("设备数量已到上限")
	}
	addr := cmd.Address
	if addr == "" {
		addr = a.cfg.Listen
	}
	if cmd.Mobile {
		e := a.mobile.entry
		if e == nil {
			return "", errors.New("跨网入口已关闭，请重试")
		}
		addr = e.Addr().String()
	} else if cmd.LocalNetwork && a.cfg.Listen != "" && addr != a.cfg.Listen {
		scope, err := currentScope(addr)
		if err != nil {
			return "", err
		}
		if err := a.listenLANLocked(lanEndpoint{addr, scope}); err != nil {
			return "", err
		}
	} else if err := a.listenLocked(addr); err != nil {
		return "", err
	}
	code := randText(32)
	a.invitation = invitation{Address: addr, Digest: digest(code), Expiry: time.Now().Add(10 * time.Minute), Manage: cmd.Manage}
	a.syncLANLocked()
	a.maintainMobileLocked()
	if cmd.Mobile {
		a.eventLocked("配对", "已生成 Wi-Fi / 5G 一次性连接码，10 分钟内有效。")
		return mobileInvite(a.mobile.entry.addr, code, a.cfg.Certificate), nil
	}
	a.eventLocked("配对", "已创建一次性邀请，10 分钟内有效。")
	return compactInvite(addr, code, a.cfg.Certificate), nil
}
func (a *controller) stopHost() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent != nil {
		return errors.New("当前设备不是主机")
	}
	if len(a.cfg.Members) > 0 {
		return errors.New("请先移除已配对设备")
	}
	c := a.cfg.copy()
	c.Listen = ""
	c.MobilePaused = false
	if err := a.updateLocked(c); err != nil {
		return err
	}
	if a.hub != nil {
		a.hub.Close()
		a.hub = nil
	}
	a.discoveryLocked()
	a.closeLANLocked()
	a.stopMobileLocked()
	a.invitation = invitation{}
	a.eventLocked("配对", "已关闭配对入口")
	return nil
}
func (a *controller) acceptPeers(l net.Listener, cfg *tls.Config) {
	limit := make(chan struct{}, 12)
	for {
		c, err := l.Accept()
		if err != nil {
			a.mu.Lock()
			if a.mobileListenerLocked(l) {
				a.stopMobileLocked()
			}
			if a.lan == l {
				a.closeLANLocked()
			}
			if a.hub == l && a.ctx.Err() == nil {
				l.Close()
				a.hub = nil
				a.discoveryLocked()
				a.notify()
			}
			a.mu.Unlock()
			return
		}
		ip := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		a.mu.Lock()
		allowed := a.listenerLocked(l) && (l != a.lan || a.lanBind.Scope.Subnet.Contains(ip))
		a.mu.Unlock()
		if !privateIP(ip) || !allowed {
			c.Close()
			continue
		}
		select {
		case limit <- struct{}{}:
			go func() { defer func() { <-limit }(); a.acceptProtocol(l, c, cfg) }()
		default:
			c.Close()
		}
	}
}
func (a *controller) handshake(l net.Listener, c *tls.Conn) {
	owned := false
	defer func() {
		if !owned {
			c.Close()
		}
	}()
	c.SetDeadline(time.Now().Add(7 * time.Second))
	if err := c.HandshakeContext(a.ctx); err != nil || c.ConnectionState().NegotiatedProtocol != "linkflow/1" {
		return
	}
	v, err := readFrame(c, 4096)
	if err != nil || !v.Who.valid() {
		return
	}
	if len(v.Key) != 43 {
		return
	}
	a.mu.Lock()
	if !a.listenerLocked(l) || a.cfg.Parent != nil || v.Who.ID == a.cfg.Local.ID {
		a.mu.Unlock()
		return
	}
	m, known := a.cfg.Members[v.Who.ID]
	if v.Kind == "pair" {
		inv := a.invitation
		if known || inv.Address != l.Addr().String() || !time.Now().Before(inv.Expiry) || !equalKey(inv.Digest, digest(v.Key)) || len(a.cfg.Members) >= deviceLimit {
			a.mu.Unlock()
			_ = frame(c, wire{Error: "邀请已过期、已使用或该设备已配对"})
			return
		}
		secret := randText(32)
		cfg := a.cfg.copy()
		newMember := member{Mobile: a.mobileListenerLocked(l), Identity: v.Who, Digest: digest(secret), Manage: inv.Manage}
		if l == a.lan {
			endpoint := a.lanBind
			newMember.LAN = &endpoint
		}
		cfg.Members[v.Who.ID] = newMember
		if a.updateLocked(cfg) != nil {
			a.mu.Unlock()
			return
		}
		a.invitation = invitation{}
		a.eventLocked("设备", "新设备已配对 · "+v.Who.Name)
		a.mu.Unlock()
		_ = frame(c, wire{OK: true, Key: secret, Who: cfg.Local, Manage: inv.Manage, IsClassic: a.legacy != nil})
		return
	}
	if !known || a.mobileListenerLocked(l) != m.Mobile || (l == a.lan && (m.LAN == nil || *m.LAN != a.lanBind)) || !equalKey(m.Digest, digest(v.Key)) || v.Kind != "attach" {
		a.mu.Unlock()
		return
	}
	self := a.cfg.Local
	a.mu.Unlock()
	if frame(c, wire{OK: true, Who: self, Manage: m.Manage}) != nil {
		return
	}
	c.SetDeadline(time.Time{})
	sess, err := yamux.Server(c, muxSettings())
	if err != nil {
		return
	}
	owned = true
	p := &peer{id: v.Who, session: sess, manage: m.Manage, seen: time.Now()}
	if addr, ok := c.RemoteAddr().(*net.TCPAddr); ok && !m.Mobile {
		if ip := addr.AddrPort().Addr().Unmap(); ip.Is4() && ip.IsPrivate() {
			p.directLAN = ip.String()
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current, valid := a.cfg.Members[v.Who.ID]
	if !valid || current.Digest != m.Digest || !a.listenerLocked(l) || a.ctx.Err() != nil {
		go sess.Close()
		return
	}
	old := a.peers[p.id.ID]
	a.peers[p.id.ID] = p
	if old != nil {
		go old.session.Close()
	}
	a.eventLocked("设备", p.id.Name+" 已连接")
	go a.serveStreams(p, false)
}
func (a *controller) contact(addr string, cert []byte, msg wire) (net.Conn, wire, error) {
	var reply wire
	if !validEndpoint(addr) && !mobileEndpoint(addr) {
		return nil, reply, errors.New("设备组地址无效")
	}
	tlsCfg, err := clientTLS(cert)
	if err != nil {
		return nil, reply, err
	}
	ctx, stop := context.WithTimeout(a.ctx, 7*time.Second)
	defer stop()
	conn, err := a.dialPeer(ctx, addr)
	if err != nil {
		if mobileEndpoint(addr) {
			return nil, reply, mobileAccessError(err)
		}
		return nil, reply, errors.New("主机连接失败，请检查网络或跨网入口")
	}
	c := tls.Client(conn, tlsCfg)
	err = c.HandshakeContext(ctx)
	if err != nil {
		c.Close()
	}
	if err != nil {
		return nil, reply, errors.New("主机不可达或证书未通过校验，请核对网络与邀请")
	}
	c.SetDeadline(time.Now().Add(6 * time.Second))
	if err = frame(c, msg); err == nil {
		reply, err = readFrame(c, 4096)
	}
	if err != nil || !reply.OK || !reply.Who.valid() {
		c.Close()
		return nil, wire{}, errors.New("配对未获确认，请确认邀请仍有效且没有重复加入")
	}
	c.SetDeadline(time.Time{})
	return c, reply, nil
}
func (a *controller) join(cmd command) error {
	a.changes.Lock()
	defer a.changes.Unlock()
	a.mu.Lock()
	if a.bridge.Enabled || a.cfg.Parent != nil || a.hub != nil || len(a.cfg.Members) > 0 || a.mode != "off" {
		a.mu.Unlock()
		return errors.New("请先停止联动、加速和配对监听，并解除已有配对")
	}
	self := a.cfg.Local
	a.mu.Unlock()
	inv, err := a.decodeLink(cmd.Invite)
	if err != nil {
		return err
	}
	msg := wire{Kind: "pair", Who: self, Key: inv.Token}
	c, reply, err := a.contact(inv.Address, inv.Certificate, msg)
	if err != nil {
		return err
	}
	c.Close()
	if len(reply.Key) != 43 || reply.Who.ID == self.ID {
		return errors.New("无效的主机回复")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hub != nil || a.cfg.Parent != nil || len(a.cfg.Members) > 0 || a.mode != "off" {
		return errors.New("设备状态已变化，请重新配对")
	}
	cfg := a.cfg.copy()
	cfg.Listen = ""
	cfg.Parent = &registration{ID: reply.Who.ID, Host: reply.Who.Name, Address: inv.Address, Token: reply.Key, Certificate: inv.Certificate, Manage: reply.Manage}
	cfg.Share = cmd.Share && !reply.IsClassic
	if err = a.updateLocked(cfg); err != nil {
		return err
	}
	a.eventLocked("配对", "已加入 "+reply.Who.Name)
	a.notify()
	return nil
}
func (a *controller) leave() error {
	a.changes.Lock()
	defer a.changes.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent == nil {
		return errors.New("尚未加入主机")
	}
	cfg := a.cfg.copy()
	cfg.Parent = nil
	cfg.Share = false
	// A new local identity lets an offline device rejoin from an invitation
	// without impersonating its previous registration.
	cfg.Local.ID = randText(16)
	if err := a.updateLocked(cfg); err != nil {
		return err
	}
	if a.parent != nil {
		peer := a.parent
		go func() {
			_, _ = requestUntil(peer.session, wire{Kind: "leave"}, time.Now().Add(3*time.Second))
			peer.session.Close()
		}()
		a.parent = nil
	}
	a.memberWant = false
	a.detachFlowsLocked()
	a.sharing.reset(a.ctx)
	a.gatewaySkip = nil
	a.usageSkip = nil
	a.parentStatus = snapshot{}
	a.mode = "off"
	a.target = cfg.Local.ID
	a.eventLocked("设备", "已退出设备组。主机可从列表中移除旧记录。")
	a.notify()
	return nil
}
func (a *controller) attach(reg *registration, id identity, addr string) error {
	c, msg, err := a.contact(addr, reg.Certificate, wire{Kind: "attach", Who: id, Key: reg.Token})
	if err != nil {
		return err
	}
	if msg.Who.ID != reg.ID {
		c.Close()
		return errors.New("设备身份发生变化")
	}
	session, err := yamux.Client(c, muxSettings())
	if err != nil {
		c.Close()
		return err
	}
	p := &peer{id: msg.Who, session: session, manage: msg.Manage, seen: time.Now()}
	a.mu.Lock()
	if a.cfg.Parent != reg || a.parent != nil || a.ctx.Err() != nil {
		a.mu.Unlock()
		session.Close()
		return errors.New("连接已取消")
	}
	if addr != reg.Address {
		cfg, updated := a.cfg.copy(), *reg
		updated.Address = addr
		cfg.Parent = &updated
		if err := a.updateLocked(cfg); err != nil {
			a.mu.Unlock()
			session.Close()
			return err
		}
		a.eventLocked("设备", "已验证并更新本组主机地址。")
	}
	a.parent = p
	a.parentSeen = time.Time{}
	a.mu.Unlock()
	go a.serveStreams(p, true)
	return nil
}
func (a *controller) serveStreams(p *peer, upstream bool) {
	defer func() {
		p.session.Close()
		a.mu.Lock()
		defer a.mu.Unlock()
		if upstream {
			if a.parent == p {
				a.parent = nil
				a.parentSeen = time.Time{}
				a.memberWant = false
				a.detachFlowsLocked()
				a.sharing.reset(a.ctx)
				a.notify()
			}
		} else if a.peers[p.id.ID] == p {
			delete(a.peers, p.id.ID)
			a.eventLocked("设备", p.id.Name+" 已离线")
			if a.target == p.id.ID || a.pending == p.id.ID || p.lease && a.mode != "off" {
				a.receiverLostLocked(p.id.ID, "接收端已离线")
				a.notify()
			}
		}
	}()
	// Only short-lived headers and control RPCs use this per-peer budget.
	// A data stream moves to the shared budget before dialing an exit.
	headers := make(chan struct{}, 8)
	for {
		s, err := p.session.AcceptStream()
		if err != nil {
			return
		}
		select {
		case headers <- struct{}{}:
			go a.stream(p, s, upstream, headers)
		case <-p.session.CloseChan():
			return
		case <-a.ctx.Done():
			return
		}
	}
}
func (a *controller) stream(p *peer, s *yamux.Stream, fromHub bool, budget chan struct{}) {
	defer s.Close()
	defer func() { <-budget }()
	s.SetDeadline(time.Now().Add(12 * time.Second))
	req, err := readFrame(s, 12000)
	if err != nil {
		return
	}
	if req.Kind == "open" || req.Kind == "egress" || req.Kind == "hold" {
		select {
		case a.slots <- struct{}{}:
			<-budget
			budget = a.slots
		default:
			return
		}
	}
	if fromHub {
		a.mu.Lock()
		allow := a.cfg.Share && a.parent == p
		a.mu.Unlock()
		if !allow || req.Kind != "egress" || !validWeb(req.Address) || req.SkipAck != "" && req.SkipAck != lanKey(localLAN()) {
			return
		}
		a.exchange(s, req, true, "")
		return
	}
	a.mu.Lock()
	if a.peers[p.id.ID] != p {
		a.mu.Unlock()
		return
	}
	switch req.Kind {
	case "hold":
		scope, allowed := a.admitHoldLocked(p, req.Ack)
		a.mu.Unlock()
		if allowed {
			a.serveHold(s, scope)
		}
		return
	case "leave":
		cfg := a.cfg.copy()
		delete(cfg.Members, p.id.ID)
		if a.updateLocked(cfg) != nil {
			a.mu.Unlock()
			return
		}
		a.syncLANLocked()
		a.maintainMobileLocked()
		delete(a.peers, p.id.ID)
		if a.target == p.id.ID || a.pending == p.id.ID || p.lease && a.mode != "off" {
			a.receiverLostLocked(p.id.ID, "接收端已退出设备组")
		}
		a.eventLocked("设备", p.id.Name+" 已退出设备组。")
		a.mu.Unlock()
		a.notify()
		_ = frame(s, wire{OK: true})
		go p.session.Close()
	case "status":
		if req.Usage != nil && req.Usage.Load.Gateway != req.Gateway {
			req.Usage = nil
		}
		a.receiveUsageLocked(p, req.Usage)
		p.share = req.Share
		p.ready = req.Ready
		p.active = req.Active
		p.lan = validLAN(req.LAN)
		p.gateway = req.Gateway
		p.skipAck = req.SkipAck
		p.seen = time.Now()
		if req.Who.valid() && req.Who.ID == p.id.ID {
			p.id.Name = req.Who.Name
		}
		p.rtt = max(int64(0), min(int64(60000), req.RTT))
		p.state = ""
		if !req.Ready {
			p.state = "接入端未就绪"
		}
		if p.releasing && !req.Active && !req.Settling && req.Ack == a.revision {
			p.lease, p.releasing = false, false
			a.notify()
		}
		if a.pending == p.id.ID && p.lease && p.active && p.ready && req.Ack == a.revision && a.releasedLocked(p.id.ID) {
			a.target = p.id.ID
			a.pending = ""
			a.note = ""
			a.eventLocked("设备", "已切换到 "+p.id.Name)
			if a.unifiedHost() {
				select {
				case a.desktop.pool.wake <- struct{}{}:
				default:
				}
			}
			a.notify()
		}
		if (a.pending == p.id.ID || a.target == p.id.ID) && !p.ready {
			a.receiverLostLocked(p.id.ID, p.id.Name+" 接入失败")
			a.notify()
		}
		a.setReceiverReportLocked(p, req.Receiver)
		want := (a.pending == p.id.ID || a.target == p.id.ID) && a.mode == "pool" && !a.quitting && a.releasedLocked(p.id.ID)
		if want {
			p.lease, p.releasing = true, false
		} else if p.lease {
			p.releasing = true
		}
		var skip, usageSkip []string
		if (want || a.assist.enabled) && p.gateway {
			skip = a.gatewayListLocked()
			usageSkip = a.gatewayUsageSkipLocked(time.Now())
		}
		snap := a.snapshotLocked()
		snap.Listen = ""
		snap.RouterURL = ""
		snap.Extra = nil
		snap.Proxy = ""
		snap.Bridge = bridgeView{}
		snap.LocalHost = false
		snap.Linked = nil
		if snap.Unified {
			// Keep system logs and configuration on their originating desktop.
			snap.Events = append([]event(nil), a.log...)
			snap.Issue = ""
			snap.Note = ""
			for i := range snap.Devices {
				if snap.Devices[i].SystemDevice {
					snap.Devices[i].Status = ""
				}
			}
		}
		if !p.manage {
			snap.Events = nil
			snap.Domains = nil
			snap.Issue = ""
		}
		a.mu.Unlock()
		_ = frame(s, wire{OK: true, State: &snap, Want: want, LAN: skip, UsageSkip: usageSkip})
	case "control":
		allow := p.manage && req.Cmd != nil
		a.mu.Unlock()
		if !allow {
			return
		}
		var err error
		if a.legacy != nil {
			err = a.legacy.command(a.ctx, *req.Cmd)
			a.notify()
		} else {
			err = a.controlHost(*req.Cmd, p.id.ID)
		}
		if err != nil {
			_ = frame(s, wire{Error: err.Error()})
		} else {
			_ = frame(s, wire{OK: true})
		}
	case "open":
		allow := a.pending == "" && a.target == p.id.ID && a.mode == "pool" && p.active && p.ready && time.Since(p.seen) < 12*time.Second
		a.mu.Unlock()
		if !allow || !validWeb(req.Address) {
			return
		}
		a.exchange(s, req, false, p.id.ID)
	default:
		a.mu.Unlock()
	}
}
func request(sess *yamux.Session, q wire) (wire, error) {
	return requestUntil(sess, q, time.Now().Add(6*time.Second))
}
func requestUntil(sess *yamux.Session, q wire, deadline time.Time) (wire, error) {
	s, err := sess.OpenStream()
	if err != nil {
		return wire{}, err
	}
	defer s.Close()
	s.SetDeadline(deadline)
	if err = frame(s, q); err != nil {
		return wire{}, err
	}
	return readFrame(s, 384*1024)
}
func (a *controller) syncMember(p *peer) bool {
	a.mu.Lock()
	body := wire{Kind: "status", Who: a.cfg.Local, Share: a.cfg.Share, Ready: a.issue == "", Active: a.applied, RTT: p.rtt}
	body.Ack = a.parentStatus.Revision
	body.Settling = a.changing || a.restorePending
	body.Gateway = a.cfg.Backend == "router"
	body.Receiver = a.receiverReportLocked()
	sampledAt := a.localUsage.at
	if v := a.parentStatus.Assist; v != nil && v.Mode == "auto" && a.localUsage.session == v.Generation && a.localUsage.fresh(time.Now()) {
		body.Usage = &usageMessage{Generation: v.Generation, Load: a.localUsage.load}
	}
	body.SkipAck = a.gatewayAck
	last := a.parentSeen
	if last.IsZero() {
		last = p.seen
	}
	a.mu.Unlock()
	if body.Share {
		body.LAN = localLAN()
	}
	start := time.Now()
	if body.Usage != nil {
		body.Usage.AgeMS = start.Sub(sampledAt).Milliseconds()
	}
	expires := last.Add(12 * time.Second)
	if !start.Before(expires) {
		p.session.Close()
		return false
	}
	deadline := start.Add(6 * time.Second)
	if expires.Before(deadline) {
		deadline = expires
	}
	resp, err := requestUntil(p.session, body, deadline)
	if err != nil && !p.session.IsClosed() && time.Now().Before(expires) {
		// Losing one stream doesn't invalidate an otherwise live session.
		// Never renew the last successful heartbeat on a missed reply.
		var ne net.Error
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, yamux.ErrConnectionReset) || errors.Is(err, yamux.ErrStreamClosed) ||
			errors.As(err, &ne) && ne.Timeout() {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.parent == p && !a.parentSeen.IsZero() && a.applied && !p.session.IsClosed()
		}
	}
	if err != nil || !resp.OK || resp.State == nil || resp.State.HostID != p.id.ID && !resp.State.ControlOnly {
		p.session.Close()
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.parent != p || p.session.IsClosed() {
		return false
	}
	p.rtt = time.Since(start).Milliseconds()
	a.parentStatus = *resp.State
	a.parentSeen = time.Now()
	a.gatewaySkip = resp.LAN
	a.usageSkip = validLAN(resp.UsageSkip)
	return resp.Want
}
func (a *controller) expireReceiverLocked(now time.Time) {
	if a.pending != "" && now.After(a.until) {
		a.receiverLostLocked(a.pending, "目标设备接入超时")
	}
	for id, p := range a.peers {
		if now.Sub(p.seen) > 12*time.Second {
			if a.target == id || a.pending == id {
				a.receiverLostLocked(id, "目标设备无响应")
			}
			go p.session.Close()
		}
	}
}

func (a *controller) watch() {
	tick := time.NewTicker(1750 * time.Millisecond)
	defer tick.Stop()
	var next time.Time
	var attempts int
	var retryListen, checkLAN time.Time
	var listenDelay time.Duration
	for {
		a.mu.Lock()
		if a.ctx.Err() != nil {
			a.mu.Unlock()
			return
		}
		now := time.Now()
		if !now.Before(checkLAN) {
			a.maintainMobileLocked()
			a.syncLANLocked()
			checkLAN = now.Add(4 * time.Second)
		}
		if a.hub != nil && (listenDelay != 0 || !now.Before(retryListen)) {
			a.checkListenerLocked()
			retryListen = now.Add(4 * time.Second)
		}
		if a.cfg.Parent != nil || a.cfg.Listen == "" || a.hub != nil {
			listenDelay = 0
		} else if listenDelay == 0 {
			// run already tried the saved address once.
			listenDelay = time.Second
			retryListen = now.Add(listenDelay)
		} else if !now.Before(retryListen) {
			if a.restoreListenerLocked() == nil {
				listenDelay = 0
				a.eventLocked("配对", "已恢复主机监听 · "+a.cfg.Listen)
			} else {
				listenDelay = min(2*listenDelay, 30*time.Second)
				retryListen = now.Add(listenDelay)
			}
		}
		a.expireReceiverLocked(now)
		parent, peerConn, local, applied := a.cfg.Parent, a.parent, a.cfg.Local, a.applied
		want := a.mode != "off" && a.target == local.ID && a.pending == ""
		a.mu.Unlock()
		if parent != nil {
			want = false
			if peerConn == nil && applied {
				// Restore local routing before the potentially slow reconnect.
				a.queueInput(false)
			}
			if peerConn == nil && now.After(next) {
				if a.reconnect(parent, local) != nil {
					attempts = min(attempts+1, 5)
					next = time.Now().Add(time.Second * time.Duration(attempts*2))
				} else {
					attempts = 0
					next = time.Time{}
				}
				a.mu.Lock()
				peerConn = a.parent
				a.mu.Unlock()
			}
			if peerConn != nil {
				want = a.syncMember(peerConn)
			}
		} else {
			attempts = 0
			next = time.Time{}
		}
		a.queueInput(want)
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		case <-a.wake:
		}
	}
}
func (a *controller) checkLinks() {
	a.mu.Lock()
	peers := make([]*peer, 0, len(a.peers))
	for _, p := range a.peers {
		peers = append(peers, p)
	}
	a.mu.Unlock()
	ready := 0
	for _, p := range peers {
		r, err := p.session.Ping()
		if err == nil {
			a.mu.Lock()
			p.rtt = r.Milliseconds()
			a.mu.Unlock()
			ready++
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.note = fmt.Sprintf("检测完成，%d 台设备应答，%d 台已配对。", ready, len(a.cfg.Members))
	a.eventLocked("诊断", a.note)
}
