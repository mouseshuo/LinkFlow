//go:build linux && !android

package main

import (
	"net/netip"
	"strings"
	"testing"
)

func TestGatewayExclusionsAndExpiry(t *testing.T) {
	g := &gateway{netname: "br-lan", subnet: netip.MustParsePrefix("192.168.5.1/24")}
	valid := "192.168.5.99"
	addresses := []string{valid, valid, "::1", "10.1.1.1", "192.168.5.2; delete table", "not an address"}
	script := g.rules("192.168.5.1", addresses) + g.refresh()
	if strings.Count(script, valid) != 1 || strings.Contains(script, "delete table") || strings.Contains(script, "10.1.1.1") {
		t.Fatal("unsafe or unfiltered addresses")
	}
	guards := []string{"ip saddr != 192.168.5.0/24 return", "ip saddr @senders return", "ip daddr { 0.0.0.0/8", "iifname @enabled", "tcp dport { 80, 443, 8080, 8443 }", "redirect to :17938", "\"br-lan\" timeout 12s"}
	last := -1
	for _, guard := range guards {
		if next := strings.Index(script, guard); next <= last {
			t.Errorf("missing or out of order %q", guard)
		} else {
			last = next
		}
	}
	if s := g.updateExclusions(nil); s != "flush set ip linkflow_portable senders\n" {
		t.Fatal("stale sender list")
	}
}
