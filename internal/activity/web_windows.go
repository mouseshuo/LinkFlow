package activity

import (
	"encoding/binary"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The basic IP Helper tables omit owning processes and modules.
var (
	ipHelper     = windows.NewLazySystemDLL("iphlpapi.dll")
	getTCPTable  = ipHelper.NewProc("GetTcpTable")
	getTCP6Table = ipHelper.NewProc("GetTcp6Table")
)

func webDemand() bool {
	return (windowsWebTable(getTCPTable, false) | windowsWebTable(getTCP6Table, true)).allowed()
}

func windowsWebTable(proc *windows.LazyProc, ipv6 bool) webSignals {
	if proc.Find() != nil {
		return incompleteTable
	}
	// Retry once if the initial buffer was too small. Request no sorting.
	size := uint32(8192)
	for attempt := 0; attempt < 2 && size <= maxWebTable; attempt++ {
		buf := make([]byte, size)
		status, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
		if status == 0 && size <= uint32(len(buf)) {
			signals := windowsWebRows(buf[:size], ipv6)
			clear(buf)
			return signals
		}
		clear(buf)
		if status != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size <= uint32(len(buf)) {
			return incompleteTable
		}
	}
	return incompleteTable
}

func windowsWebRows(buf []byte, ipv6 bool) webSignals {
	// tcpmib.h MIB_TCPROW / MIB_TCP6ROW use network byte order for the
	// address bytes and the first two bytes of each DWORD port.
	const established = 5
	width, addrBytes, srcPort, dstAddr, dstPort := 20, 4, 8, 12, 16
	if ipv6 {
		width, addrBytes, srcPort, dstAddr, dstPort = 52, 16, 24, 28, 48
	}
	if len(buf) < 4 {
		return incompleteTable
	}
	n := binary.LittleEndian.Uint32(buf)
	buf = buf[4:]
	if n > uint32(len(buf)/width) {
		return incompleteTable
	}
	var signals webSignals
	for range n {
		row := buf[:width]
		buf = buf[width:]
		if binary.LittleEndian.Uint32(row) != established {
			continue
		}
		port := binary.BigEndian.Uint16(row[dstPort:])
		if !webPort(port) && !filePort(port) {
			continue
		}
		src, _ := netip.AddrFromSlice(row[4 : 4+addrBytes])
		dst, _ := netip.AddrFromSlice(row[dstAddr : dstAddr+addrBytes])
		signals |= clientSignals(netip.AddrPortFrom(src, binary.BigEndian.Uint16(row[srcPort:])), netip.AddrPortFrom(dst, port))
	}
	return signals
}
