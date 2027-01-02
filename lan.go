package main

import (
	"errors"
	"net"
	"net/netip"
	"time"
)

// A second endpoint is opt-in. Persist it only with the devices that
// paired through it. Never move the original listener or bind a wildcard.
type lanEndpoint struct {
	Address string
	Scope   listenScope
}

func (a *controller) listenerLocked(l net.Listener) bool {
	return l != nil && (l == a.hub || l == a.lan || a.mobileListenerLocked(l)) && a.ctx.Err() == nil
}

func (a *controller) savedLANLocked() *lanEndpoint {
	for _, m := range a.cfg.Members {
		if m.LAN != nil {
			return m.LAN
		}
	}
	return nil
}

func (a *controller) closeLANLocked() {
	if a.lan != nil {
		a.lan.Close()
		a.lan = nil
	}
}

func (a *controller) listenLANLocked(ep lanEndpoint) error {
	addr, err := netip.ParseAddrPort(ep.Address)
	if err != nil || !validEndpoint(ep.Address) || !addr.Addr().IsPrivate() || !ep.Scope.Subnet.Contains(addr.Addr()) || a.cfg.Parent != nil || a.cfg.Listen == "" || a.ctx.Err() != nil {
		return errors.New("请选择连接到同一路由器的局域网网卡")
	}
	if saved := a.savedLANLocked(); saved != nil && *saved != ep {
		return errors.New("已有设备使用另一个局域网入口，请选择原网卡或先移除相关设备")
	}
	if a.lan != nil && a.lanBind == ep {
		return nil
	}
	tc, err := a.cfg.serverTLS()
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", ep.Address)
	if err != nil {
		return errors.New("无法开启局域网入口，请检查网卡和端口")
	}
	a.closeLANLocked()
	a.lan = l
	a.lanBind = ep
	go a.acceptPeers(l, tc)
	return nil
}

func (a *controller) syncLANLocked() {
	ep := a.savedLANLocked()
	if ep == nil && a.lanBind.Address != "" && a.invitation.Address == a.lanBind.Address && time.Now().Before(a.invitation.Expiry) {
		ep = &a.lanBind
	}
	if ep == nil || ep.Address == a.cfg.Listen || a.ctx.Err() != nil {
		a.closeLANLocked()
		return
	}
	scope, err := currentScope(ep.Address)
	if err != nil || scope != ep.Scope {
		a.closeLANLocked()
		return
	}
	if a.lan == nil {
		_ = a.listenLANLocked(*ep)
	}
}
