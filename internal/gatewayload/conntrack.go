package gatewayload

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"hash/maphash"
	"net/netip"
	"strconv"
)

type filter struct {
	lan   netip.Prefix
	skip  map[netip.Addr]bool
	seed  maphash.Seed
	scope uint64
}

func newFilter(lan netip.Prefix, excluded []netip.Addr, seed maphash.Seed) filter {
	f := filter{lan: lan, seed: seed, scope: maphash.Comparable(seed, lan)}
	f.skip = map[netip.Addr]bool{lan.Addr(): true}
	for _, a := range excluded {
		ip := a.Unmap()
		if f.skip[ip] {
			continue
		}
		if lan.Contains(ip) {
			f.skip[ip] = true
			f.scope ^= maphash.Comparable(seed, ip.As4())
		} else if ip.Is6() && ip.IsGlobalUnicast() && ip.Zone() == "" {
			f.skip[ip] = true
			f.scope ^= maphash.Comparable(seed, ip.As16())
		}
	}
	return f
}

func validLAN(lan netip.Prefix) bool {
	return lan.IsValid() && lan.Addr().Is4() && lan.Bits() >= 8 && lan.Bits() <= 30 &&
		lan.Masked().Addr().IsPrivate() && validHost(lan.Addr(), lan)
}

func validHost(ip netip.Addr, lan netip.Prefix) bool {
	if !ip.IsPrivate() || !lan.Contains(ip) {
		return false
	}
	addr := ip.As4()
	mask := ^uint32(0) >> lan.Bits()
	host := binary.BigEndian.Uint32(addr[:]) & mask
	return host != 0 && host != mask
}

// Match the gateway's reserved-address exclusions beyond RFC 1918, loopback,
// link-local and multicast, which are already handled by netip.
var special = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func public(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

type tuple struct {
	src, dst     netip.Addr
	sport, dport uint16
	size         uint64
	hasSize      bool
}

// Parse procfs's dotted decimal directly from the scanner buffer. Passing the
// whole address to netip.ParseAddr would allocate four strings per TCP row.
func parseIPv4(raw []byte) netip.Addr {
	var addr [4]byte
	for i := range addr {
		octet, rest, dot := bytes.Cut(raw, []byte("."))
		if dot != (i < 3) || len(octet) == 0 || len(octet) > 3 || (len(octet) > 1 && octet[0] == '0') {
			return netip.Addr{}
		}
		n, err := strconv.ParseUint(string(octet), 10, 8)
		if err != nil {
			return netip.Addr{}
		}
		addr[i], raw = byte(n), rest
	}
	return netip.AddrFrom4(addr)
}

// Fully expanded procfs addresses are eight fixed-width groups. Decode them
// directly without allocating a string for every address in a router dump.
func parseIPv6(raw []byte) netip.Addr {
	if bytes.IndexByte(raw, '%') >= 0 {
		return netip.Addr{}
	}
	if len(raw) != 39 || bytes.IndexByte(raw, '.') >= 0 {
		ip, _ := netip.ParseAddr(string(raw))
		return ip
	}
	var addr [16]byte
	for i := range 8 {
		if i > 0 && raw[5*i-1] != ':' {
			return netip.Addr{}
		}
		if _, err := hex.Decode(addr[2*i:2*i+2], raw[5*i:5*i+4]); err != nil {
			return netip.Addr{}
		}
	}
	return netip.AddrFrom16(addr)
}

func (t *tuple) field(k, v []byte, ipv6 bool) bool {
	switch string(k) {
	case "src", "dst":
		var ip netip.Addr
		if ipv6 {
			ip = parseIPv6(v)
			if !ip.Is6() || ip.Is4In6() || !ip.IsGlobalUnicast() {
				return false
			}
		} else {
			ip = parseIPv4(v)
			if !ip.IsValid() {
				return false
			}
		}
		if string(k) == "src" {
			t.src = ip
		} else if !t.dst.IsValid() {
			t.dst = ip
		} else {
			return false
		}
	case "sport", "dport":
		n, err := strconv.ParseUint(string(v), 10, 16)
		if err != nil || n == 0 {
			return false
		}
		if string(k) == "sport" && t.sport == 0 {
			t.sport = uint16(n)
		} else if string(k) == "dport" && t.dport == 0 {
			t.dport = uint16(n)
		} else {
			return false
		}
	case "bytes":
		n, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil || t.hasSize {
			return false
		}
		t.size, t.hasSize = n, true
	}
	return true
}

func (f filter) parse(line []byte) (flow, client uint64, volume counters, ok bool) {
	var directions [2]tuple
	header := [...]string{"ipv4", "2", "tcp", "6", "", "ESTABLISHED"}
	dir, index := -1, 0
	udp, ipv6 := false, false
	for token := range bytes.FieldsSeq(line) {
		if index == 0 && string(token) == "ipv6" {
			ipv6 = true
			header[0], header[1] = "ipv6", "10"
		}
		if index == 2 && string(token) == "udp" {
			udp = true
			header[2], header[3] = "udp", "17"
		}
		// UDP has no TCP state column. Offloaded entries on some
		// gateways also omit the expiry. Require the original tuple.
		if udp && (index == 5 || index == 4 && bytes.HasPrefix(token, []byte("src=")) &&
			(bytes.Contains(line, []byte("[OFFLOAD]")) || bytes.Contains(line, []byte("[HW_OFFLOAD]")))) {
			if !bytes.HasPrefix(token, []byte("src=")) {
				return
			}
			index = len(header)
		}
		if index < len(header) {
			if index == 4 {
				// Some kernels omit the expiry column for offloaded flows.
				if string(token) == "ESTABLISHED" &&
					(bytes.Contains(line, []byte("[OFFLOAD]")) || bytes.Contains(line, []byte("[HW_OFFLOAD]"))) {
					index = len(header)
					continue
				}
				ttl, err := strconv.ParseUint(string(token), 10, 32)
				if err != nil || ttl == 0 {
					return
				}
			} else if string(token) != header[index] {
				return
			}
			index++
			continue
		}
		if string(token) == "[UNREPLIED]" && !(ipv6 && udp) {
			return
		}
		k, v, found := bytes.Cut(token, []byte("="))
		if !found {
			continue
		}
		if string(k) == "src" {
			dir++
		}
		if dir < 0 || dir > 1 || !directions[dir].field(k, v, ipv6) {
			return
		}
	}
	orig, reply := directions[0], directions[1]
	if f.skip[orig.src] || orig.sport == 0 || orig.dport == 0 || !reply.dst.IsGlobalUnicast() || reply.dport == 0 {
		return
	}
	direct := reply.src == orig.dst && reply.sport == orig.dport
	if ipv6 {
		// The configured bridge prefix is IPv4. IPv6 cannot establish which
		// downstream terminal is eligible, even for TCP on a web port. Keep
		// only the keyed flow identity for idle protection, never a client ID.
		if !direct || !orig.src.IsValid() || !orig.dst.IsValid() || orig.src == orig.dst {
			return
		}
		key := struct {
			src, dst     [16]byte
			sport, dport uint16
			udp          bool
		}{orig.src.As16(), orig.dst.As16(), orig.sport, orig.dport, udp}
		flow = maphash.Comparable(f.seed, key)
		volume = counters{down: reply.size, up: orig.size, metered: orig.hasSize && reply.hasSize, other: true}
		return flow, 0, volume, true
	}
	if !validHost(orig.src, f.lan) || !public(orig.dst) {
		return
	}
	web := false
	switch orig.dport {
	case 80, 443, 8080, 8443:
		web = !udp
	}
	// SNAT changes the reply destination and possibly its port. Keep the
	// gateway's own transparent redirect, but reject other DNAT (e.g. hairpin).
	redirect := web && reply.src == f.lan.Addr() && reply.sport == 17938 &&
		reply.dst == orig.src && reply.dport == orig.sport
	if !direct && !redirect {
		return
	}
	key := struct {
		src, dst     [4]byte
		sport, dport uint16
		udp          bool
	}{orig.src.As4(), orig.dst.As4(), orig.sport, orig.dport, udp}
	flow = maphash.Comparable(f.seed, key)
	client = maphash.Comparable(f.seed, key.src)
	volume = counters{down: reply.size, up: orig.size, metered: orig.hasSize && reply.hasSize, other: !web}
	return flow, client, volume, true
}
