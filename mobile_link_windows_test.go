package main

import (
	"encoding/json"
	"testing"
)

func TestFunnelIsolation(t *testing.T) {
	var state funnelStatus
	if err := json.Unmarshal([]byte(`{"TCP":{"443":{"HTTPS":true}},"Foreground":{"other":{"TCP":{"8443":{"TCPForward":"127.0.0.1:40001","TerminateTLS":"pc.tail.ts.net"}},"AllowFunnel":{"pc.tail.ts.net:8443":true}}}}`), &state); err != nil {
		t.Fatal(err)
	}
	if !state.portInUse() || !state.routes("pc.tail.ts.net:8443", "127.0.0.1:40001") {
		t.Fatal("mapping missing")
	}
	if state.routes("pc.tail.ts.net:8443", "127.0.0.1:40002") || state.routes("wrong.tail.ts.net:8443", "127.0.0.1:40001") {
		t.Fatal("unrelated mapping accepted")
	}
	delete(state.Foreground, "other")
	if state.portInUse() {
		t.Fatal("existing HTTPS service interfered")
	}
}
