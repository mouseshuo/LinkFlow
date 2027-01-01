package main

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Only sharing members report IPv4 addresses. The host forwards the deduplicated
// list solely to the currently selected gateway, never to the web console.
func validLAN(addrs []string) []string {
	if len(addrs) > 32 {
		return nil
	}
	clean := make([]string, 0, len(addrs))
	for _, s := range addrs {
		ip, err := netip.ParseAddr(s)
		if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.String() != s {
			return nil
		}
		clean = append(clean, s)
	}
	slices.Sort(clean)
	return slices.Compact(clean)
}
func localLAN() []string {
	ips := []string{}
	for _, card := range networkCards() {
		if ip, e := netip.ParseAddr(card.Address); e == nil && ip.Is4() && ip.IsPrivate() {
			ips = append(ips, card.Address)
		}
	}
	return validLAN(ips)
}
func lanKey(list []string) string {
	return digest(strings.Join(list, ","))
}
func (a *controller) gatewayListLocked() []string {
	all := localLAN()
	for _, p := range a.peers {
		if p.share && time.Since(p.seen) < 12*time.Second {
			all = append(all, p.lan...)
		}
	}
	slices.Sort(all)
	return slices.Compact(all)
}
func (a *controller) guardExitsLocked(opts []exit) []exit {
	gateway := a.peers[a.target]
	if gateway == nil || !gateway.gateway || a.mode != "pool" {
		return opts
	}
	// The router itself is never redirected by its own prerouting chain.
	// All other senders must wait until the router has committed the address set.
	ack := gateway.skipAck == lanKey(a.gatewayListLocked())
	for i := range opts {
		e := &opts[i]
		if e.owner == a.target {
			continue
		}
		if !ack {
			e.available = false
		} else if e.peer != nil {
			addresses := a.peers[e.owner].lan
			if len(addresses) == 0 {
				e.available = false
				continue
			}
			e.guard = lanKey(addresses)
		} else if len(localLAN()) == 0 {
			e.available = false
		}
	}
	return opts
}
