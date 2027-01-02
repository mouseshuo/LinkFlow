package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testApp(t *testing.T, name string) *controller {
	t.Helper()
	dir := t.TempDir()
	cfg, err := readConfig(dir, name, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := newController(dir, cfg)
	t.Cleanup(a.close)
	return a
}
func runTestApp(t *testing.T, a *controller) {
	t.Helper()
	if err := a.run(); err != nil {
		t.Fatal(err)
	}
}
func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}
func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("condition was not satisfied within ten seconds")
}
func ok(t *testing.T, a *controller, cmd command) string {
	t.Helper()
	result, err := a.ctrl(cmd)
	if err != nil {
		t.Fatalf("%s failed: %v", cmd.Op, err)
	}
	return result
}
func reject(t *testing.T, a *controller, cmd command) {
	t.Helper()
	if _, err := a.ctrl(cmd); err == nil {
		t.Fatalf("%s should not succeed", cmd.Op)
	}
}
func TestRememberPairedGroup(t *testing.T) {
	host, guest, extra := testApp(t, "Host"), testApp(t, "Guest"), testApp(t, "Other")
	runTestApp(t, host)
	runTestApp(t, guest)
	addr := freeAddress(t)
	code := ok(t, host, command{Op: "invite", Address: addr, Manage: true})
	if !strings.HasPrefix(qrCode(code), "data:image/png;base64,") {
		t.Fatal("QR missing")
	}
	ok(t, guest, command{Op: "join", Invite: code})
	eventually(t, func() bool { return guest.state().Online })
	if !guest.state().Manage || guest.state().Share || guest.state().Mode != "off" {
		t.Fatal("incorrect defaults")
	}
	code = ok(t, host, command{Op: "invite"})
	ok(t, host, command{Op: "cancel-invite"})
	reject(t, extra, command{Op: "join", Invite: code})
	for _, a := range []*controller{host, guest} {
		a.mu.Lock()
		cfg := a.cfg.copy()
		a.mu.Unlock()
		dir := t.TempDir()
		data, _ := json.Marshal(cfg)
		var raw map[string]any
		json.Unmarshal(data, &raw)
		raw["Account"] = map[string]string{"Name": "retired", "Credentials": "discard"}
		if cfg.Parent != nil {
			raw["Parent"].(map[string]any)["Account"] = "retired"
		}
		data, _ = json.Marshal(raw)
		file := filepath.Join(dir, "config.json")
		if err := saveFile(file, data); err != nil {
			t.Fatal(err)
		}
		got, err := readConfig(dir, "", 0)
		if err != nil || got.Local.ID != cfg.Local.ID || len(got.Members) != len(cfg.Members) || cfg.Parent != nil && (got.Parent == nil || got.Parent.Token != cfg.Parent.Token || !got.Parent.Manage) {
			t.Fatal("lost existing pairing")
		}
		data, err = os.ReadFile(file)
		if err != nil || bytes.Contains(data, []byte("retired")) {
			t.Fatal("obsolete settings retained")
		}
	}
}

func TestInviteAndPermissions(t *testing.T) {
	host, guest, extra := testApp(t, "Host"), testApp(t, "Guest"), testApp(t, "Other")
	runTestApp(t, host)
	runTestApp(t, guest)
	addr := freeAddress(t)
	ticket := ok(t, host, command{Op: "invite", Address: addr})
	host.mu.Lock()
	host.invitation.Expiry = time.Now().Add(-time.Minute)
	host.mu.Unlock()
	reject(t, guest, command{Op: "join", Invite: ticket})
	ticket = ok(t, host, command{Op: "invite", Address: addr})
	ok(t, guest, command{Op: "join", Invite: ticket, Share: true})
	reject(t, extra, command{Op: "join", Invite: ticket})
	eventually(t, func() bool {
		return guest.state().Online && len(host.state().Lanes) == 2 && host.state().Devices[1].Ready
	})
	s := guest.state()
	if s.Manage || len(s.Domains) > 0 || s.Listen != "" || s.RouterURL != "" || len(s.Events) > 0 || len(s.Interfaces) > 0 {
		t.Fatal("unauthorized settings visible")
	}
	reject(t, guest, command{Op: "mode", Mode: "pool"})
	reject(t, guest, command{Op: "invite", Address: addr})
	ok(t, host, command{Op: "select", ID: s.LocalID})
	eventually(t, func() bool { return host.state().Target == s.LocalID && guest.state().Enabled })
	ok(t, host, command{Op: "forget", ID: s.LocalID})
	eventually(t, func() bool {
		return !guest.state().Online && !guest.state().Enabled && host.state().Target == host.state().HostID
	})
	reject(t, host, command{Op: "select", ID: s.LocalID})
	ok(t, host, command{Op: "stop-sharing"})
	if host.state().Listen != "" {
		t.Fatal("pairing still enabled")
	}
}
func TestLocalAPI(t *testing.T) {
	a := testApp(t, "Local")
	runTestApp(t, a)
	u, err := newUI(a)
	if err != nil {
		t.Fatal(err)
	}
	defer u.close()
	r, err := readRuntime(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	path := "http://" + r.Addr
	get := func(method, url, token, host, origin, content string) int {
		req, err := http.NewRequest(method, path+url, strings.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	if get("GET", "/api/state", "", "", "", "") != 401 || get("GET", "/api/state", r.Key, "evil.example", "", "") != 403 || get("POST", "/api/quit", r.Key, "", "https://evil.example", "{}") != 403 || get("GET", "/api/state", r.Key, "", "", "") != 200 {
		t.Fatal("local endpoint authentication failed")
	}
	link, err := r.launchURL()
	if err != nil {
		t.Fatal(err)
	}
	_, ticket, exists := strings.Cut(link, "#")
	if !exists || ticket == r.Key || get("POST", "/api/session", ticket, "", "", "{}") != 200 || get("POST", "/api/session", ticket, "", "", "{}") != 401 {
		t.Fatal("launch ticket was not single use")
	}
	if get("POST", "/api/action", r.Key, "", "", fmt.Sprintf("%q", "invalid")) != 400 {
		t.Fatal("unexpected request accepted")
	}
	if get("POST", "/api/action", r.Key, "", "", `{"Op":"mode","Mode":"pool","Bad":true}`) != 400 {
		t.Fatal("unknown field accepted")
	}
	if get("POST", "/api/issue", r.Key, "", "", "{}") != 404 || get("POST", "/api/action", r.Key, "", "", "{\"Op\":\"login\"}") != 409 {
		t.Fatal("retired API accepted")
	}
	if !strings.Contains(string(exportCSV([]event{{time.Now(), "test", "=example"}})), "'=example") {
		t.Fatal("spreadsheet cell not escaped")
	}
}
