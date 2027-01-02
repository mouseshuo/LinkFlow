package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDesktopOverlay(t *testing.T) {
	var data classicDashboard
	err := json.Unmarshal([]byte(`{"Version":3,"Online":true,"ModeValue":1,"Target":"desk","Peers":[{"Key":"desk","Ready":true}],"Lanes":[{"Key":"hub","Usable":true},{"Key":"desk","Usable":true},{"Key":"pad","Usable":true}]}`), &data)
	if err != nil {
		t.Fatal(err)
	}
	client := classicClient{aliases: map[string]string{"desk": "Laptop", "pad": "Tablet"}, localID: "desk"}
	s := client.dashboard(data, "hub")
	s.LocalID = "desk"
	if len(s.Devices) != 3 || len(s.Lanes) != 3 || s.Devices[2].Ready || !s.Devices[2].Share || !s.Devices[2].Online || s.Lanes[2].Name != "Tablet" || !systemReady(s, true) {
		t.Fatal("missing or selectable exit-only node")
	}
	if _, err := classicOperation(s, command{Op: "select", ID: "pad"}); err == nil {
		t.Fatal("selected exit-only device")
	}
	s.Pending = "hub"
	if systemReady(s, true) {
		t.Fatal("download enabled during handoff")
	}
}
func TestDesktopSeparation(t *testing.T) {
	group, engine := testApp(t, "QR"), testApp(t, "System")
	engine.legacy = &classicClient{localID: "desk"}
	group.desktop = &desktopSystem{engine: engine, group: group}
	ui, err := newUI(group)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.close()
	for _, route := range []string{"state", "system/state"} {
		b, err := ui.access.call(route, nil)
		var v snapshot
		if err != nil || json.Unmarshal(b, &v) != nil || !v.HasSystem || v.SystemView != (route == "system/state") {
			t.Fatalf("incorrect view %s", route)
		}
	}
	for _, op := range []string{"invite", "join", "share", "backend", "rebind-host", "account-create"} {
		if _, err := ui.access.call("system/action", command{Op: op}); err == nil {
			t.Fatal("crossed profile boundary", op)
		}
	}
	for _, op := range []string{"tool", "apps", "login"} {
		if _, err := ui.access.call("action", command{Op: op}); err == nil {
			t.Fatal("accepted system command", op)
		}
	}
	if _, err := ui.access.call("system/quit", struct{}{}); err == nil {
		t.Fatal("quit crossed profile boundary")
	}
	if _, err := systemApps([]string{"a.exe", "..\\a.exe"}); err == nil {
		t.Fatal("accepted a path")
	}
	if _, err := systemApps(strings.Split("valid.exe|foo.exe\nother.exe", "|")); err == nil {
		t.Fatal("accepted embedded newline")
	}
	if op, err := systemApps([]string{" a.exe ", "A.exe", "b.exe"}); err != nil || op != "save:a.exe\nb.exe" {
		t.Fatal("unexpected list")
	}
	if group.desktop.toolPath("../x") != "" {
		t.Fatal("unlisted tool accepted")
	}
}
