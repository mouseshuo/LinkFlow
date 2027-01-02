package activity

import "net/netip"

// WebDemand corroborates measured downloads with an established public web
// connection. A concurrent private file service can account for the traffic,
// so even an idle NAS mount suppresses the signal. No endpoints are kept.
func WebDemand() bool { return webDemand() }

const maxWebTable = 256 << 10

// Combine all rows and address families before deciding. A public keep-alive
// must not mask a file connection or an incomplete second table.
type webSignals uint8

const (
	publicWeb webSignals = 1 << iota
	privateFiles
	incompleteTable
)

func (s webSignals) allowed() bool { return s == publicWeb }

// Additional special-purpose networks beyond private, multicast, link-local
// and loopback addresses already rejected by netip. Group tunnels use private,
// loopback or shared IPv4 addresses, even when configured on a web port.
var specialWebNetworks = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3ffe::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

func webPort(port uint16) bool {
	return port == 80 || port == 443 || port == 8080 || port == 8443
}

func filePort(port uint16) bool {
	switch port {
	case 22, 139, 445, 548, 873, 2049:
		return true
	}
	return false
}

func clientSignals(local, remote netip.AddrPort) webSignals {
	if !local.IsValid() || !remote.IsValid() {
		return incompleteTable
	}
	src, dst := local.Addr().Unmap(), remote.Addr().Unmap()
	if src == dst || src.BitLen() != dst.BitLen() ||
		local.Port() == 0 || webPort(local.Port()) || filePort(local.Port()) {
		return 0
	}
	// NFS clients may use a reserved source port. Check the remote service
	// before applying the high client-port requirement for web connections.
	if filePort(remote.Port()) && (dst.IsPrivate() || dst.IsLinkLocalUnicast()) &&
		(src.IsGlobalUnicast() || src.IsLinkLocalUnicast()) {
		return privateFiles
	}
	if !src.IsGlobalUnicast() || !dst.IsGlobalUnicast() || !webPort(remote.Port()) ||
		local.Port() < 1024 || dst.IsPrivate() || (dst.Is6() && !globalIPv6.Contains(dst)) {
		return 0
	}
	for _, reserved := range specialWebNetworks {
		if reserved.Contains(dst) {
			return 0
		}
	}
	return publicWeb
}
