package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

// The authorized prefix is captured at bind time, never inferred from the
// replacement address. Older configurations must first bind the exact IP.
type listenScope struct {
	Interface, Hardware string
	Index               int `json:",omitempty"`
	Subnet              netip.Prefix
}

func interfaceScope(n net.Interface) listenScope {
	s := listenScope{Interface: n.Name}
	if len(n.HardwareAddr) > 0 {
		s.Hardware = digest(n.HardwareAddr.String())
	} else {
		// A virtual adapter may not have a hardware address.
		s.Index = n.Index
	}
	return s
}

type localAddress struct {
	networkCard
	scope listenScope
}

var errListenScope = errors.New("原网卡或私网网段不可用，请重新选择主机地址")

func scopeAt(ip netip.Addr, cards []localAddress) (listenScope, error) {
	var scope listenScope
	for _, card := range cards {
		if card.Address != ip.String() {
			continue
		}
		if scope.Interface != "" || !card.Private || card.Name == "" {
			return listenScope{}, errListenScope
		}
		scope = card.scope
	}
	if scope.Interface == "" {
		return listenScope{}, errListenScope
	}
	return scope, nil
}

func currentScope(addr string) (listenScope, error) {
	if !validEndpoint(addr) {
		return listenScope{}, errors.New("请选择局域网或组网工具的本机 IPv4 地址")
	}
	ep, _ := netip.ParseAddrPort(addr)
	if ep.Addr().String() == "127.0.0.1" {
		return listenScope{}, nil
	}
	return scopeAt(ep.Addr(), localIPv4())
}

// Only move an absent address. A port collision, a reused IP, or multiple
// possible replacements must never cause a switch to another address.
func replacementAddress(addr string, scope listenScope, cards []localAddress) string {
	old, err := netip.ParseAddrPort(addr)
	if err != nil || !validEndpoint(addr) || scope.Interface == "" || !scope.Subnet.Contains(old.Addr()) {
		return ""
	}
	// Reject unusually broad interface masks that include public networks.
	private := false
	for _, block := range []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"), cgnat,
	} {
		if block.Contains(old.Addr()) && scope.Subnet.Bits() >= block.Bits() {
			private = true
		}
	}
	if !private {
		return ""
	}
	var candidate netip.Addr
	for _, card := range cards {
		if card.Address == old.Addr().String() {
			return ""
		}
		if card.scope != scope || !card.Private {
			continue
		}
		ip, err := netip.ParseAddr(card.Address)
		if err != nil || !scope.Subnet.Contains(ip) {
			continue
		}
		if candidate.IsValid() {
			return ""
		}
		candidate = ip
	}
	if !candidate.IsValid() {
		return ""
	}
	if _, err := scopeAt(candidate, cards); err != nil {
		return ""
	}
	return netip.AddrPortFrom(candidate, old.Port()).String()
}

func (a *controller) rebindHost(addr string) error {
	a.changes.Lock()
	defer a.changes.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Listen == "" || a.cfg.Parent != nil {
		return errors.New("请先在主机上创建配对邀请")
	}
	if lan := a.savedLANLocked(); lan != nil && lan.Address == addr {
		return errors.New("此地址已用作局域网入口，请保留原主机地址")
	}
	if err := a.bindHostLocked(addr, listenScope{}); err != nil {
		return err
	}
	a.eventLocked("配对", "已确认主机地址 · "+addr)
	a.notify()
	return nil
}

func (a *controller) bindHostLocked(addr string, required listenScope) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	if a.cfg.Parent != nil {
		return errors.New("已加入设备组，请在主机上操作")
	}
	scope, err := currentScope(addr)
	if err != nil {
		return err
	}
	if required != (listenScope{}) && required != scope {
		return errListenScope
	}
	if a.hub != nil && addr == a.hub.Addr().String() {
		if scope != a.cfg.ListenScope {
			cfg := a.cfg.copy()
			cfg.ListenScope = scope
			if err := a.updateLocked(cfg); err != nil {
				return err
			}
			a.invitation = invitation{}
			a.discoveryLocked()
		}
		return nil
	}
	tc, err := a.cfg.serverTLS()
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", addr)
	if err != nil {
		return errors.New("无法监听此地址，请检查网卡和端口")
	}
	if addr != a.cfg.Listen || scope != a.cfg.ListenScope {
		cfg := a.cfg.copy()
		cfg.Listen, cfg.ListenScope = addr, scope
		err = a.updateLocked(cfg)
	}
	if err == nil {
		err = a.ctx.Err()
	}
	if err != nil {
		l.Close()
		return err
	}
	if a.hub != nil {
		a.hub.Close()
	}
	a.hub = l
	a.discoveryLocked()
	if !a.mobileActiveLocked() {
		a.invitation = invitation{}
	}
	go a.acceptPeers(l, tc)
	return nil
}

func (a *controller) checkListenerLocked() {
	scope, err := currentScope(a.cfg.Listen)
	if err == nil && scope == a.cfg.ListenScope {
		return
	}
	a.hub.Close()
	a.hub = nil
	a.discoveryLocked()
	if !a.mobileActiveLocked() {
		a.invitation = invitation{}
	}
	a.eventLocked("配对", "原监听地址已失效，等待原网卡和网段恢复。")
}

func (a *controller) restoreListenerLocked() error {
	addr, scope := a.cfg.Listen, a.cfg.ListenScope
	if scope.Subnet.IsValid() {
		if next := replacementAddress(addr, scope, localIPv4()); next != "" {
			addr = next
		}
	}
	return a.bindHostLocked(addr, scope)
}

func (a *controller) reconnect(reg *registration, id identity) error {
	if !a.canReconnect(reg) {
		return errors.New("连接已取消")
	}
	err := a.attach(reg, id, reg.Address)
	ep, _ := netip.ParseAddrPort(reg.Address)
	if err == nil || mobileEndpoint(reg.Address) || ep.Addr().IsLoopback() || !goodID(reg.ID) {
		return err
	}
	return a.rediscover(reg, id, findHost)
}

func (a *controller) canReconnect(reg *registration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ctx.Err() == nil && a.cfg.Parent == reg && a.parent == nil
}

func (a *controller) rediscover(reg *registration, id identity, lookup func(context.Context, string) (string, error)) error {
	if !a.canReconnect(reg) {
		return errors.New("连接已取消")
	}
	addr, err := lookup(a.ctx, reg.ID)
	if err != nil {
		return err
	}
	if addr == reg.Address || !a.canReconnect(reg) {
		return errors.New("未发现新的主机地址")
	}
	// Discovery provides only a hint. Never fetch a new certificate: attach verifies the original pin, device ID and registration.
	return a.attach(reg, id, addr)
}
