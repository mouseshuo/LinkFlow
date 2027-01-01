package main

import (
	"bytes"
	"crypto/tls"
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
func TestIndependentGroups(t *testing.T) {
	first, second, member := testApp(t, "Desk One"), testApp(t, "Desk Two"), testApp(t, "Mobile")
	accounts, err := issueLogins("lab", 2)
	if err != nil || accounts[0].Password == accounts[1].Password || accounts[0].Account == accounts[1].Account {
		t.Fatal("expected independent login pairs")
	}
	a, b := accounts[0], accounts[1]
	for _, c := range []*controller{first, second, member} {
		runTestApp(t, c)
	}
	addr, other := freeAddress(t), freeAddress(t)
	ok(t, first, command{Op: "account-create", Account: a.Account, Password: a.Password, Address: addr})
	ok(t, second, command{Op: "account-create", Account: b.Account, Password: b.Password, Address: other})
	reject(t, member, command{Op: "login", Account: a.Account, Password: b.Password, Address: addr})
	reject(t, member, command{Op: "login", Account: b.Account, Password: b.Password, Address: addr})
	reject(t, member, command{Op: "login", Account: a.Account, Password: a.Password, Address: other})
	if len(first.state().Devices) != 1 || len(second.state().Devices) != 1 {
		t.Fatal("invalid login registered a device")
	}
	ok(t, member, command{Op: "login", Account: a.Account, Password: a.Password, Address: addr})
	eventually(t, func() bool {
		return member.state().Manage && len(first.state().Devices) == 2 && first.state().Devices[1].Ready
	})
	if member.state().Mode != "off" || member.state().Share || first.state().Mode != "off" {
		t.Fatal("login changed acceleration or sharing")
	}
	for _, unit := range []*controller{first, member, second} {
		raw, err := os.ReadFile(filepath.Join(unit.dir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(a.Password)) || bytes.Contains(raw, []byte(b.Password)) {
			t.Fatal("plaintext account password on disk")
		}
		data, _ := json.Marshal(unit.state())
		for _, password := range []string{a.Password, b.Password, "StoredKey", "ServerKey", "Certificate", "Token", "Proof"} {
			if bytes.Contains(data, []byte(password)) {
				t.Fatal("credentials in dashboard")
			}
		}
	}
	ok(t, member, command{Op: "select", ID: member.state().LocalID})
	eventually(t, func() bool {
		return first.state().Target == member.state().LocalID && member.state().Enabled && member.state().Pending == ""
	})
	if second.state().Mode != "off" || len(second.state().Devices) != 1 {
		t.Fatal("second group affected by first group")
	}
	ok(t, first, command{Op: "mode", Mode: "off"})
	eventually(t, func() bool { return !member.state().Enabled })
	member.close()
	saved, err := readConfig(member.dir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	again := newController(member.dir, saved)
	t.Cleanup(again.close)
	runTestApp(t, again)
	eventually(t, func() bool { return again.state().Manage && len(again.state().Devices) == 2 })
	reject(t, first, command{Op: "password", CurrentPassword: "not-the-old-password", Password: b.Password})
	ok(t, first, command{Op: "password", CurrentPassword: a.Password, Password: b.Password})
	eventually(t, func() bool { return !again.state().Online && len(first.state().Devices) == 1 })
	ok(t, again, command{Op: "leave"})
	reject(t, again, command{Op: "login", Account: a.Account, Password: a.Password, Address: addr})
	ok(t, again, command{Op: "login", Account: a.Account, Password: b.Password, Address: addr})
	eventually(t, func() bool { return again.state().Online })
	ok(t, first, command{Op: "account-close", CurrentPassword: b.Password})
	eventually(t, func() bool { return !again.state().Online && len(first.state().Devices) == 1 })
	ok(t, first, command{Op: "stop-sharing"})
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
func TestLoginParametersAndCredentialBoundary(t *testing.T) {
	if _, e := issueLogins("ab", 2); e == nil {
		t.Fatal("bad prefix")
	}
	if _, e := issueLogins("devices", 101); e == nil {
		t.Fatal("oversize issue batch")
	}
	if _, e := credentials("test", "tiny", "salt"); e == nil {
		t.Fatal("weak password")
	}
	login, _ := json.Marshal(wire{Kind: "login", password: "no-plaintext-password"})
	if bytes.Contains(login, []byte("no-plaintext-password")) {
		t.Fatal("login wire contains a password")
	}
	v := loginLimit{}
	for i := 0; i < 8; i++ {
		if !v.take("host") {
			t.Fatal("early throttle")
		}
	}
	if v.take("host") || !v.take("other") {
		t.Fatal("login throttle not isolated")
	}
	cfg, _ := createIdentity("one")
	cn, _ := clientTLS(cfg.Certificate)
	if cn.InsecureSkipVerify || cn.MinVersion != tls.VersionTLS13 || cn.RootCAs == nil {
		t.Fatal("missing certificate checks")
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
	if !exists || ticket == r.Key || get("POST", "/api/login", ticket, "", "", "{}") != 200 || get("POST", "/api/login", ticket, "", "", "{}") != 401 {
		t.Fatal("launch ticket was not single use")
	}
	if get("POST", "/api/action", r.Key, "", "", fmt.Sprintf("%q", "invalid")) != 400 {
		t.Fatal("unexpected request accepted")
	}
	if get("POST", "/api/action", r.Key, "", "", `{"Op":"mode","Mode":"pool","Bad":true}`) != 400 {
		t.Fatal("unknown field accepted")
	}
	out, err := r.call("issue", map[string]any{"prefix": "local", "count": 3})
	var users []issuedLogin
	if err != nil || json.Unmarshal(out, &users) != nil || len(users) != 3 {
		t.Fatal("local issuing failed")
	}
	if a.state().AccountID != "" || a.state().Listen != "" {
		t.Fatal("issuer started or joined a group")
	}
	if !strings.Contains(string(exportCSV([]event{{time.Now(), "test", "=example"}})), "'=example") {
		t.Fatal("spreadsheet cell not escaped")
	}
}
