package activity

import (
	"encoding/binary"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

func readLinks() []link {
	raw, err := route.FetchRIB(unix.AF_UNSPEC, unix.NET_RT_IFLIST2, 0)
	if err != nil {
		return nil
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	return darwinLinks(raw, func(name string) (bool, bool) {
		// SIOCGIFMEDIA takes a packed ifmediareq. A zero count and null
		// list request just the current status, including physical carrier.
		var req struct {
			Name                                 [unix.IFNAMSIZ]byte
			Current, Mask, Status, Active, Count int32
			List                                 [8]byte
		}
		copy(req.Name[:], name)
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), unix.SIOCGIFMEDIA, uintptr(unsafe.Pointer(&req)))
		const valid, active = 1, 2 // IFM_AVALID, IFM_ACTIVE
		return req.Status&active != 0, errno == 0 && req.Status&valid != 0
	})
}

func darwinLinks(raw []byte, carrier func(string) (bool, bool)) []link {
	var links []link
	for len(raw) > 0 {
		if len(raw) < 4 {
			return nil
		}
		n := int(binary.NativeEndian.Uint16(raw))
		if n < 4 || n > len(raw) {
			return nil
		}
		record := raw[:n]
		raw = raw[n:]
		if record[3] != unix.RTM_IFINFO2 {
			continue
		}
		if n < unix.SizeofIfMsghdr2 || record[2] != unix.RTM_VERSION {
			return nil
		}
		// Routing messages can have only 4-byte alignment. Copy to an
		// aligned struct before reading the 64-bit byte counters.
		var h unix.IfMsghdr2
		copy(unsafe.Slice((*byte)(unsafe.Pointer(&h)), unix.SizeofIfMsghdr2), record)
		const up = unix.IFF_UP | unix.IFF_RUNNING
		if h.Flags&(up|unix.IFF_LOOPBACK) != up || h.Data.Type != unix.IFT_ETHER {
			continue
		}
		// Wi-Fi, Ethernet and USB adapters use enN. Exclude Apple's
		// auxiliary Wi-Fi links (awdl/llw), bridges and VM interfaces.
		addr := record[unix.SizeofIfMsghdr2:]
		if h.Addrs&unix.RTA_IFP == 0 || len(addr) < 8 || addr[1] != unix.AF_LINK ||
			int(addr[0]) > len(addr) || 8+int(addr[5]) > int(addr[0]) {
			return nil
		}
		name := string(addr[8 : 8+int(addr[5])])
		if !strings.HasPrefix(name, "en") || len(name) <= 2 || len(name) >= unix.IFNAMSIZ ||
			strings.Trim(name[2:], "0123456789") != "" {
			continue
		}
		active, ok := carrier(name)
		if !ok {
			return nil
		}
		if active {
			changed := h.Data.Lastchange
			generation := uint64(uint32(changed.Sec))<<32 | uint64(uint32(changed.Usec))
			links = append(links, link{uint64(h.Index), generation, h.Data.Ibytes, h.Data.Obytes})
		}
	}
	return links
}
