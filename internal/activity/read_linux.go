//go:build linux && !android

package activity

import (
	"encoding/binary"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func readLinks() []link {
	raw, err := syscall.NetlinkRIB(unix.RTM_GETLINK, unix.AF_UNSPEC)
	if err != nil {
		return nil
	}
	messages, err := syscall.ParseNetlinkMessage(raw)
	if err != nil {
		return nil
	}
	return linuxLinks(messages, "/sys/class/net/")
}

func linuxLinks(messages []syscall.NetlinkMessage, root string) []link {
	var links []link
	order := binary.NativeEndian
	for _, m := range messages {
		if m.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
			return nil
		}
		if m.Header.Type == unix.NLMSG_DONE {
			if len(m.Data) >= 4 && order.Uint32(m.Data) != 0 {
				return nil
			}
			return links
		}
		if m.Header.Type != unix.RTM_NEWLINK || len(m.Data) < unix.SizeofIfInfomsg {
			return nil
		}
		kind := order.Uint16(m.Data[2:])
		index := order.Uint32(m.Data[4:])
		flags := order.Uint32(m.Data[8:])
		const up = unix.IFF_UP | unix.IFF_RUNNING | unix.IFF_LOWER_UP
		if flags&(up|unix.IFF_LOOPBACK|unix.IFF_DORMANT) != up ||
			(kind != unix.ARPHRD_ETHER && kind != unix.ARPHRD_RAWIP && kind != unix.ARPHRD_IEEE80211) {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&m)
		if err != nil {
			return nil
		}
		var name string
		var stats []byte
		var parent, changes uint32
		for _, a := range attrs {
			switch a.Attr.Type {
			case unix.IFLA_IFNAME:
				name = unix.ByteSliceToString(a.Value)
			case unix.IFLA_STATS64:
				stats = a.Value
			case unix.IFLA_LINK, unix.IFLA_CARRIER_CHANGES:
				if len(a.Value) < 4 {
					return nil
				}
				if a.Attr.Type == unix.IFLA_LINK {
					parent = order.Uint32(a.Value)
				} else {
					changes = order.Uint32(a.Value)
				}
			}
		}
		// Skip stacked devices such as VLANs and DSA ports, then require a
		// backing device. Pure software links have no device entry in sysfs.
		if parent != 0 && parent != index {
			continue
		}
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			return nil
		}
		if _, err := os.Stat(root + name + "/device"); os.IsNotExist(err) {
			continue
		} else if err != nil || len(stats) < 32 {
			return nil
		}
		// The first fields of rtnl_link_stats64 are RX/TX packets, then bytes.
		links = append(links, link{uint64(index), uint64(changes), order.Uint64(stats[16:]), order.Uint64(stats[24:])})
	}
	return nil // Incomplete dump.
}
