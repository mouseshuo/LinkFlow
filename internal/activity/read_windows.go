package activity

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func readLinks() []link {
	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) != nil || table == nil {
		return nil
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	rows := unsafe.Slice(&table.Table[0], table.NumEntries)
	var links []link
	for i := range rows {
		r := &rows[i]
		if physical(r) {
			links = append(links, link{uint64(r.InterfaceIndex), r.InterfaceLuid, r.InOctets, r.OutOctets})
		}
	}
	return links
}

func physical(r *windows.MibIfRow2) bool {
	// MIB_IF_ROW2.InterfaceAndOperStatusFlags from netioapi.h.
	const (
		hardware        = 1 << 0
		filter          = 1 << 1
		unauthenticated = 1 << 3
		disconnected    = 1 << 4
		paused          = 1 << 5
		lowPower        = 1 << 6
		endpoint        = 1 << 7
		wwanGSM         = 243
		wwanCDMA        = 244
	)
	if r.InterfaceAndOperStatusFlags&(hardware|filter|unauthenticated|disconnected|paused|lowPower|endpoint) != hardware ||
		r.TunnelType != 0 || r.OperStatus != windows.IfOperStatusUp || r.AdminStatus != 1 || r.MediaConnectState != 1 {
		return false
	}
	switch r.Type {
	case windows.IF_TYPE_ETHERNET_CSMACD, windows.IF_TYPE_IEEE80211, wwanGSM, wwanCDMA:
		return true
	}
	return false
}
