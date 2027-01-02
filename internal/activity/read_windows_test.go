package activity

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPhysicalLinks(t *testing.T) {
	r := windows.MibIfRow2{
		Type: windows.IF_TYPE_ETHERNET_CSMACD, InterfaceAndOperStatusFlags: 5,
		OperStatus: windows.IfOperStatusUp, AdminStatus: 1, MediaConnectState: 1,
	}
	for _, kind := range []uint32{windows.IF_TYPE_ETHERNET_CSMACD, windows.IF_TYPE_IEEE80211, 243, 244} {
		r.Type = kind
		if !physical(&r) {
			t.Errorf("excluded active physical link type %d", kind)
		}
	}
	r.Type = windows.IF_TYPE_ETHERNET_CSMACD
	for name, change := range map[string]func(*windows.MibIfRow2){
		"software":      func(v *windows.MibIfRow2) { v.InterfaceAndOperStatusFlags = 0 },
		"filter":        func(v *windows.MibIfRow2) { v.InterfaceAndOperStatusFlags |= 2 },
		"disconnected":  func(v *windows.MibIfRow2) { v.InterfaceAndOperStatusFlags |= 16 },
		"paused":        func(v *windows.MibIfRow2) { v.InterfaceAndOperStatusFlags |= 32 },
		"endpoint":      func(v *windows.MibIfRow2) { v.InterfaceAndOperStatusFlags |= 128 },
		"loopback":      func(v *windows.MibIfRow2) { v.Type = windows.IF_TYPE_SOFTWARE_LOOPBACK },
		"tunnel":        func(v *windows.MibIfRow2) { v.TunnelType = 1 },
		"down":          func(v *windows.MibIfRow2) { v.OperStatus = windows.IfOperStatusDown },
		"disabled":      func(v *windows.MibIfRow2) { v.AdminStatus = 2 },
		"unknown media": func(v *windows.MibIfRow2) { v.MediaConnectState = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			v := r
			change(&v)
			if physical(&v) {
				t.Fatal("included a nonphysical or inactive link")
			}
		})
	}
}
