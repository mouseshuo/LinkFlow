package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func qrGroupExtractToken(t *testing.T, code string) string {
	t.Helper()
	if !strings.HasPrefix(code, connectPrefix) {
		t.Fatalf("expected compact QR invite prefix %q, got %q", connectPrefix, code)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, connectPrefix))
	if err != nil || len(raw) != 54 {
		t.Fatalf("invalid compact QR invite payload: len=%d err=%v", len(raw), err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[22:])
}

func qrGroupVerifyPNG(t *testing.T, dataURI string) {
	t.Helper()
	const head = "data:image/png;base64,"
	if !strings.HasPrefix(dataURI, head) {
		t.Fatalf("expected PNG data URI, got prefix %q", dataURI[:min(len(dataURI), len(head))])
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURI, head))
	if err != nil {
		t.Fatalf("invalid base64 QR PNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("invalid QR PNG image: %v", err)
	}
	if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		t.Fatalf("unexpected QR image dimensions: %v", img.Bounds())
	}
}

func qrGroupDeviceByID(devices []device, id string) (device, bool) {
	for _, d := range devices {
		if d.ID == id {
			return d, true
		}
	}
	return device{}, false
}

func TestQRGroupTwoIndependentHosts(t *testing.T) {
	first, second := testApp(t, "Desk One"), testApp(t, "Desk Two")
	memberA, memberB := testApp(t, "Mobile One"), testApp(t, "Mobile Two")
	for _, c := range []*controller{first, second, memberA, memberB} {
		runTestApp(t, c)
	}

	addrA, addrB := freeAddress(t), freeAddress(t)
	codeA := ok(t, first, command{Op: "invite", Address: addrA, Manage: true})
	codeB := ok(t, second, command{Op: "invite", Address: addrB, Manage: true})
	if codeA == codeB {
		t.Fatal("independent hosts produced identical QR invite codes")
	}
	qrGroupVerifyPNG(t, qrCode(codeA))
	qrGroupVerifyPNG(t, qrCode(codeB))

	tokenA := qrGroupExtractToken(t, codeA)
	tokenB := qrGroupExtractToken(t, codeB)
	first.mu.Lock()
	certA := append([]byte{}, first.cfg.Certificate...)
	first.mu.Unlock()
	second.mu.Lock()
	certB := append([]byte{}, second.cfg.Certificate...)
	second.mu.Unlock()

	// Cross-group certificate pin mismatch and cross-group token mismatch must both fail
	// without registering a member or consuming either host's valid invitation.
	wrongHostPin := compactInvite(addrB, tokenA, certA)
	wrongTokenOnA := compactInvite(addrA, tokenB, certA)
	wrongTokenOnB := compactInvite(addrB, tokenA, certB)
	reject(t, memberA, command{Op: "join", Invite: wrongHostPin})
	reject(t, memberA, command{Op: "join", Invite: wrongTokenOnA})
	reject(t, memberB, command{Op: "join", Invite: wrongTokenOnB})
	if len(first.state().Devices) != 1 || len(second.state().Devices) != 1 {
		t.Fatal("cross-group rejected join registered a device")
	}

	ok(t, memberA, command{Op: "join", Invite: codeA})
	ok(t, memberB, command{Op: "join", Invite: codeB})
	eventually(t, func() bool {
		sa, sb := memberA.state(), memberB.state()
		fa, fb := first.state(), second.state()
		return sa.Online && sa.Manage && len(fa.Devices) == 2 && fa.Devices[1].Ready &&
			sb.Online && sb.Manage && len(fb.Devices) == 2 && fb.Devices[1].Ready
	})

	if first.state().Mode != "off" || memberA.state().Mode != "off" || memberA.state().Share ||
		second.state().Mode != "off" || memberB.state().Mode != "off" || memberB.state().Share {
		t.Fatal("QR pairing unexpectedly changed acceleration mode or exit sharing")
	}
	if memberA.state().HostID != first.state().LocalID || memberB.state().HostID != second.state().LocalID ||
		first.state().LocalID == second.state().LocalID {
		t.Fatal("members bound to wrong host identity")
	}
	if _, leaked := qrGroupDeviceByID(first.state().Devices, memberB.state().LocalID); leaked {
		t.Fatal("group two member appeared in group one")
	}
	if _, leaked := qrGroupDeviceByID(second.state().Devices, memberA.state().LocalID); leaked {
		t.Fatal("group one member appeared in group two")
	}

	memberA.mu.Lock()
	secretA := memberA.cfg.Parent.Token
	memberA.mu.Unlock()
	memberB.mu.Lock()
	secretB := memberB.cfg.Parent.Token
	memberB.mu.Unlock()

	for _, host := range []*controller{first, second} {
		raw, err := os.ReadFile(filepath.Join(host.dir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(secretA)) || bytes.Contains(raw, []byte(secretB)) {
			t.Fatal("plaintext member token stored on host disk")
		}
	}
	for _, unit := range []*controller{first, second, memberA, memberB} {
		data, err := json.Marshal(unit.state())
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{secretA, secretB, tokenA, tokenB, "Certificate", "Token", "Digest", "StoredKey", "ServerKey"} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatalf("sensitive material %q exposed in state snapshot", secret)
			}
		}
	}

	// Operations in group one must not affect group two, and cross-group target selection must fail.
	reject(t, memberA, command{Op: "select", ID: memberB.state().LocalID})
	ok(t, memberA, command{Op: "select", ID: memberA.state().LocalID})
	eventually(t, func() bool {
		return first.state().Target == memberA.state().LocalID && first.state().Mode == "pool" &&
			memberA.state().Enabled && memberA.state().Pending == ""
	})
	if second.state().Mode != "off" || second.state().Target != second.state().LocalID ||
		memberB.state().Enabled || len(second.state().Devices) != 2 {
		t.Fatal("second group state was altered by first group operation")
	}

	ok(t, memberB, command{Op: "mode", Mode: "local"})
	memberB.notify()
	eventually(t, func() bool {
		return second.state().Mode == "local" && memberB.state().Mode == "local"
	})
	if first.state().Mode != "pool" || first.state().Target != memberA.state().LocalID || !memberA.state().Enabled {
		t.Fatal("first group state was altered by second group operation")
	}

	ok(t, first, command{Op: "mode", Mode: "off"})
	ok(t, second, command{Op: "mode", Mode: "off"})
	memberA.notify()
	eventually(t, func() bool { return !memberA.state().Enabled && first.state().Mode == "off" })

	// A paired member cannot scan another group's QR code until it explicitly leaves its current group.
	oldMemberAID := memberA.state().LocalID
	codeB2 := ok(t, second, command{Op: "invite", Manage: false})
	reject(t, memberA, command{Op: "join", Invite: codeB2})
	ok(t, memberA, command{Op: "leave"})
	eventually(t, func() bool {
		sa := memberA.state()
		return len(first.state().Devices) == 1 && sa.Profile == "host" &&
			sa.HostID == sa.LocalID && sa.LocalID != oldMemberAID
	})
	ok(t, memberA, command{Op: "join", Invite: codeB2})
	eventually(t, func() bool {
		sa := memberA.state()
		return sa.Profile == "member" && sa.Online && sa.HostID == second.state().LocalID &&
			!sa.Manage && len(second.state().Devices) == 3
	})
}

func TestQRGroupBothRestartAndReconnect(t *testing.T) {
	hostDir, guestDir := t.TempDir(), t.TempDir()
	hostCfg1, err := readConfig(hostDir, "Main Host", 0)
	if err != nil {
		t.Fatal(err)
	}
	guestCfg1, err := readConfig(guestDir, "Travel Laptop", 0)
	if err != nil {
		t.Fatal(err)
	}

	host1 := newController(hostDir, hostCfg1)
	t.Cleanup(host1.close)
	guest1 := newController(guestDir, guestCfg1)
	t.Cleanup(guest1.close)
	runTestApp(t, host1)
	runTestApp(t, guest1)

	ui, err := newUI(host1)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := readRuntime(hostDir)
	if err != nil {
		ui.close()
		t.Fatal(err)
	}
	addr := freeAddress(t)
	out, err := rt.call("action", command{Op: "invite", Address: addr, Manage: true})
	ui.close()
	if err != nil {
		t.Fatalf("UI invite failed: %v", err)
	}
	var inviteResp struct {
		Value string
		QR    string
	}
	if err := json.Unmarshal(out, &inviteResp); err != nil {
		t.Fatal(err)
	}
	qrGroupVerifyPNG(t, inviteResp.QR)

	ok(t, guest1, command{Op: "join", Invite: inviteResp.Value, Share: true})
	eventually(t, func() bool {
		return guest1.state().Online && guest1.state().Manage && guest1.state().Share &&
			len(host1.state().Devices) == 2 && host1.state().Devices[1].Online &&
			host1.state().Devices[1].Ready && len(host1.state().Lanes) == 2
	})

	hostID := host1.state().LocalID
	guestID := guest1.state().LocalID

	// Shut down both sides completely.
	guest1.close()
	host1.close()

	hostCfg2, err := readConfig(hostDir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if hostCfg2.Local.ID != hostID || hostCfg2.Listen != addr || len(hostCfg2.Members) != 1 {
		t.Fatalf("host config not persisted across restart: listen=%q members=%d", hostCfg2.Listen, len(hostCfg2.Members))
	}
	guestCfg2, err := readConfig(guestDir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if guestCfg2.Local.ID != guestID || guestCfg2.Parent == nil || guestCfg2.Parent.ID != hostID ||
		guestCfg2.Parent.Address != addr || !guestCfg2.Parent.Manage || !guestCfg2.Share {
		t.Fatalf("guest pairing not persisted across restart: %+v", guestCfg2.Parent)
	}

	// Restart both host and guest from disk without re-pairing.
	host2 := newController(hostDir, hostCfg2)
	t.Cleanup(host2.close)
	runTestApp(t, host2)
	if host2.state().Listen != addr {
		t.Fatalf("restarted host did not restore listener %q, got %q", addr, host2.state().Listen)
	}

	guest2 := newController(guestDir, guestCfg2)
	t.Cleanup(guest2.close)
	runTestApp(t, guest2)

	eventually(t, func() bool {
		gs, hs := guest2.state(), host2.state()
		return gs.Online && gs.Manage && gs.Share && gs.HostID == hostID &&
			len(hs.Devices) == 2 && hs.Devices[1].Online && hs.Devices[1].Ready && len(hs.Lanes) == 2
	})

	// Also verify host restart while the restarted member remains running (member drops offline then reconnects).
	host2.close()
	guest2.notify()
	eventually(t, func() bool { return !guest2.state().Online })

	hostCfg3, err := readConfig(hostDir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	host3 := newController(hostDir, hostCfg3)
	t.Cleanup(host3.close)
	runTestApp(t, host3)
	if host3.state().Listen != addr {
		t.Fatalf("host3 failed to restore listener %q, got %q", addr, host3.state().Listen)
	}
	guest2.notify()
	eventually(t, func() bool {
		return guest2.state().Online && guest2.state().Manage &&
			len(host3.state().Devices) == 2 && host3.state().Devices[1].Online && host3.state().Devices[1].Ready
	})

	// Verify control and acceleration target selection work normally after full restart & reconnect.
	ok(t, guest2, command{Op: "select", ID: guestID})
	guest2.notify()
	eventually(t, func() bool {
		return host3.state().Target == guestID && host3.state().Mode == "pool" && guest2.state().Enabled
	})
}

func TestQRGroupManageVsAccessOnlyPermissions(t *testing.T) {
	host := testApp(t, "Lab Host")
	admin := testApp(t, "Admin Tablet")
	viewer := testApp(t, "Access Desktop")
	for _, c := range []*controller{host, admin, viewer} {
		runTestApp(t, c)
	}

	addr := freeAddress(t)
	accessCode := ok(t, host, command{Op: "invite", Address: addr, Manage: false})
	ok(t, viewer, command{Op: "join", Invite: accessCode, Share: true})
	eventually(t, func() bool { return viewer.state().Online })

	manageCode := ok(t, host, command{Op: "invite", Manage: true})
	ok(t, admin, command{Op: "join", Invite: manageCode, Share: false})
	eventually(t, func() bool {
		hs := host.state()
		ad, okA := qrGroupDeviceByID(hs.Devices, admin.state().LocalID)
		vd, okV := qrGroupDeviceByID(hs.Devices, viewer.state().LocalID)
		return admin.state().Online && viewer.state().Online && okA && okV &&
			ad.Online && ad.Ready && vd.Online && vd.Ready && len(hs.Lanes) == 2
	})

	hs := host.state()
	adminDev, _ := qrGroupDeviceByID(hs.Devices, admin.state().LocalID)
	viewerDev, _ := qrGroupDeviceByID(hs.Devices, viewer.state().LocalID)
	if !adminDev.Controllable || adminDev.Share {
		t.Fatalf("unexpected admin device flags on host: %+v", adminDev)
	}
	if viewerDev.Controllable || !viewerDev.Share {
		t.Fatalf("unexpected access-only device flags on host: %+v", viewerDev)
	}

	// Visibility checks: access-only member cannot see Domains, Events, or host-local settings;
	// admin member sees Domains and Events, while host-local binding details remain hidden on all members.
	vs := viewer.state()
	if vs.Manage || len(vs.Domains) != 0 || len(vs.Events) != 0 || vs.Listen != "" || vs.LocalHost || len(vs.Linked) != 0 {
		t.Fatalf("access-only member saw unauthorized host details: manage=%v domains=%d events=%d listen=%q",
			vs.Manage, len(vs.Domains), len(vs.Events), vs.Listen)
	}
	as := admin.state()
	if !as.Manage || len(as.Domains) == 0 || len(as.Events) == 0 || as.Listen != "" || as.LocalHost || len(as.Linked) != 0 {
		t.Fatalf("admin member had unexpected state visibility: manage=%v domains=%d events=%d listen=%q",
			as.Manage, len(as.Domains), len(as.Events), as.Listen)
	}

	// Access-only member must be rejected from all remote host control and host-only operations.
	for _, cmd := range []command{
		{Op: "mode", Mode: "pool"},
		{Op: "select", ID: viewer.state().LocalID},
		{Op: "policy", Adaptive: false},
		{Op: "domains", Domains: []string{"example.com"}},
		{Op: "check"},
		{Op: "invite", Address: freeAddress(t)},
		{Op: "stop-sharing"},
		{Op: "interfaces", Extra: []string{}},
	} {
		reject(t, viewer, cmd)
	}

	// Server-side enforcement: bypassing client checks over the raw yamux session must still be rejected by host.
	viewer.mu.Lock()
	viewerPeer := viewer.parent
	viewer.mu.Unlock()
	if viewerPeer == nil {
		t.Fatal("expected live viewer session")
	}
	if resp, err := request(viewerPeer.session, wire{Kind: "control", Cmd: &command{Op: "mode", Mode: "local"}}); err == nil && resp.OK {
		t.Fatal("host accepted raw control frame from access-only member")
	}
	if host.state().Mode != "off" {
		t.Fatal("access-only raw control frame mutated host mode")
	}

	// Access-only member can still update its own local settings (name and exit sharing) and sync them to host.
	ok(t, viewer, command{Op: "name", Name: "Access Node 2"})
	ok(t, viewer, command{Op: "share", Share: false})
	viewer.notify()
	eventually(t, func() bool {
		hs := host.state()
		d, ok := qrGroupDeviceByID(hs.Devices, viewer.state().LocalID)
		return ok && d.Name == "Access Node 2" && !d.Share && len(hs.Lanes) == 1
	})
	ok(t, viewer, command{Op: "share", Share: true})
	viewer.notify()
	eventually(t, func() bool {
		return len(host.state().Lanes) == 2
	})

	// Admin member still cannot perform host-local listener operations, but can manage modes, domains, policy, and target selection.
	reject(t, admin, command{Op: "invite"})
	reject(t, admin, command{Op: "stop-sharing"})
	reject(t, admin, command{Op: "interfaces", Extra: []string{}})

	ok(t, admin, command{Op: "domains", Domains: []string{"cdn.example.org"}})
	ok(t, admin, command{Op: "policy", Adaptive: false})
	ok(t, admin, command{Op: "mode", Mode: "rules"})
	admin.notify()
	viewer.notify()
	eventually(t, func() bool {
		h, a := host.state(), admin.state()
		return h.Mode == "rules" && !h.Adaptive && len(h.Domains) == 1 && h.Domains[0] == "cdn.example.org" &&
			a.Mode == "rules" && !a.Adaptive && len(a.Domains) == 1 && a.Domains[0] == "cdn.example.org"
	})
	if len(viewer.state().Domains) != 0 {
		t.Fatal("updated domains leaked to access-only member")
	}

	// Admin member selects the access-only member as acceleration target; access-only member receives traffic grant normally.
	viewerID := viewer.state().LocalID
	ok(t, admin, command{Op: "select", ID: viewerID})
	viewer.notify()
	eventually(t, func() bool {
		return host.state().Mode == "pool" && host.state().Target == viewerID && viewer.state().Enabled
	})

	ok(t, admin, command{Op: "mode", Mode: "off"})
	viewer.notify()
	eventually(t, func() bool {
		return host.state().Mode == "off" && !viewer.state().Enabled
	})
}

func TestQRGroupRevokedMemberCannotReconnect(t *testing.T) {
	host, guest, extra := testApp(t, "Host"), testApp(t, "Revoked Guest"), testApp(t, "Extra")
	runTestApp(t, host)
	runTestApp(t, guest)
	runTestApp(t, extra)

	addr := freeAddress(t)
	code := ok(t, host, command{Op: "invite", Address: addr, Manage: true})
	ok(t, guest, command{Op: "join", Invite: code, Share: true})
	eventually(t, func() bool {
		return guest.state().Online && guest.state().Manage &&
			len(host.state().Devices) == 2 && host.state().Devices[1].Ready
	})

	guestID := guest.state().LocalID
	ok(t, host, command{Op: "select", ID: guestID})
	guest.notify()
	eventually(t, func() bool {
		return host.state().Target == guestID && guest.state().Enabled
	})

	guest.mu.Lock()
	savedReg := *guest.cfg.Parent
	savedLocal := guest.cfg.Local
	guestDir := guest.dir
	guest.mu.Unlock()
	hostDir := host.dir

	// Revoke the active member on the host.
	ok(t, host, command{Op: "forget", ID: guestID})
	eventually(t, func() bool {
		gs, hs := guest.state(), host.state()
		return !gs.Online && !gs.Enabled && !gs.Manage &&
			hs.Mode == "off" && hs.Target == hs.HostID && len(hs.Devices) == 1 && len(hs.Lanes) == 1
	})
	reject(t, host, command{Op: "select", ID: guestID})
	reject(t, guest, command{Op: "mode", Mode: "local"})

	// Direct attach/reconnect attempts with the retained device token must be rejected.
	guest.mu.Lock()
	currentReg := guest.cfg.Parent
	guest.mu.Unlock()
	if err := guest.reconnect(currentReg, savedLocal); err == nil {
		t.Fatal("revoked member reconnected using retained credentials")
	}
	if err := guest.attach(&savedReg, savedLocal, addr); err == nil {
		t.Fatal("revoked member attached directly to host")
	}
	if guest.state().Online || len(host.state().Devices) != 1 {
		t.Fatal("revoked member regained online state")
	}

	// Restarting the revoked member from disk must still fail to reconnect.
	guest.close()
	reloadedGuestCfg, err := readConfig(guestDir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	guestAgain := newController(guestDir, reloadedGuestCfg)
	t.Cleanup(guestAgain.close)
	if err := guestAgain.reconnect(reloadedGuestCfg.Parent, reloadedGuestCfg.Local); err == nil {
		t.Fatal("restarted revoked member reconnected to host")
	}
	runTestApp(t, guestAgain)
	time.Sleep(250 * time.Millisecond)
	if guestAgain.state().Online || len(host.state().Devices) != 1 {
		t.Fatal("background watch reconnected a revoked member")
	}

	// Restarting the host as well confirms revocation persisted on disk and still blocks the old token.
	host.close()
	reloadedHostCfg, err := readConfig(hostDir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloadedHostCfg.Members) != 0 {
		t.Fatalf("revoked member remained in host config on disk: %d", len(reloadedHostCfg.Members))
	}
	hostAgain := newController(hostDir, reloadedHostCfg)
	t.Cleanup(hostAgain.close)
	runTestApp(t, hostAgain)
	if hostAgain.state().Listen != addr {
		t.Fatalf("restarted host did not listen on %q, got %q", addr, hostAgain.state().Listen)
	}
	if err := guestAgain.attach(reloadedGuestCfg.Parent, reloadedGuestCfg.Local, addr); err == nil {
		t.Fatal("revoked member attached after host restart")
	}
	if guestAgain.state().Online || len(hostAgain.state().Devices) != 1 {
		t.Fatal("revoked member appeared online after host restart")
	}

	// Replaying the original single-use QR invite must also fail.
	reject(t, extra, command{Op: "join", Invite: code})
	ok(t, guestAgain, command{Op: "leave"})
	reject(t, guestAgain, command{Op: "join", Invite: code})
}

func TestQRGroupMigrate31xAccountConfigPreservesPermissions(t *testing.T) {
	addr := freeAddress(t)

	hostBase, err := createIdentity("Legacy 3.1 Host")
	if err != nil {
		t.Fatal(err)
	}
	acctAdminBase, err := createIdentity("Account Admin")
	if err != nil {
		t.Fatal(err)
	}
	inviteAdminBase, err := createIdentity("Invite Admin")
	if err != nil {
		t.Fatal(err)
	}
	accessOnlyBase, err := createIdentity("Invite Viewer")
	if err != nil {
		t.Fatal(err)
	}

	acctAdminToken := randText(32)
	inviteAdminToken := randText(32)
	accessOnlyToken := randText(32)

	// Build authentic 3.1.x host config.json containing SCRAM Account verifier and ViaAccount member entries.
	hostDir := t.TempDir()
	hostBase.Listen = addr
	hostRawData, err := json.Marshal(hostBase)
	if err != nil {
		t.Fatal(err)
	}
	var hostMap map[string]any
	if err := json.Unmarshal(hostRawData, &hostMap); err != nil {
		t.Fatal(err)
	}
	hostMap["Account"] = map[string]any{
		"Name": "lab-01-legacy",
		"Credentials": map[string]any{
			"KeyFactors": map[string]any{"Salt": "c2FsdC1mb3ItMzF4LW1pZ3JhdGlvbg", "Iters": 600000},
			"StoredKey":  "dGVzdC1zdG9yZWQta2V5",
			"ServerKey":  "dGVzdC1zZXJ2ZXIta2V5",
		},
	}
	hostMap["Members"] = map[string]any{
		acctAdminBase.Local.ID: map[string]any{
			"ViaAccount": true,
			"Identity":   acctAdminBase.Local,
			"Digest":     digest(acctAdminToken),
			"Manage":     true,
		},
		inviteAdminBase.Local.ID: map[string]any{
			"ViaAccount": false,
			"Identity":   inviteAdminBase.Local,
			"Digest":     digest(inviteAdminToken),
			"Manage":     true,
		},
		accessOnlyBase.Local.ID: map[string]any{
			"ViaAccount": false,
			"Identity":   accessOnlyBase.Local,
			"Digest":     digest(accessOnlyToken),
			"Manage":     false,
		},
	}
	hostJSON, err := json.MarshalIndent(hostMap, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveFile(filepath.Join(hostDir, "config.json"), hostJSON); err != nil {
		t.Fatal(err)
	}

	writeLegacyMember := func(base config, token, accountField string, manage, share bool) string {
		dir := t.TempDir()
		base.Share = share
		raw, err := json.Marshal(base)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		// 3.1.x serialized a top-level "Account": null on members alongside Parent.Account.
		m["Account"] = nil
		m["Parent"] = map[string]any{
			"Account":     accountField,
			"ID":          hostBase.Local.ID,
			"Host":        hostBase.Local.Name,
			"Address":     addr,
			"Token":       token,
			"Certificate": hostBase.Certificate,
			"Manage":      manage,
		}
		out, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := saveFile(filepath.Join(dir, "config.json"), out); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	acctAdminDir := writeLegacyMember(acctAdminBase, acctAdminToken, "lab-01-legacy", true, false)
	inviteAdminDir := writeLegacyMember(inviteAdminBase, inviteAdminToken, "", true, false)
	accessOnlyDir := writeLegacyMember(accessOnlyBase, accessOnlyToken, "lab-01-legacy", false, true)

	// Invalid legacy config must fail validation without overwriting the original 3.1.x file on disk.
	brokenDir := t.TempDir()
	brokenMap := map[string]any{}
	if err := json.Unmarshal(hostJSON, &brokenMap); err != nil {
		t.Fatal(err)
	}
	brokenMap["Listen"] = "0.0.0.0:19467"
	brokenJSON, _ := json.MarshalIndent(brokenMap, "", "  ")
	brokenFile := filepath.Join(brokenDir, "config.json")
	if err := saveFile(brokenFile, brokenJSON); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(brokenDir, "", 0); err == nil {
		t.Fatal("expected invalid legacy config to fail validation")
	}
	afterBroken, err := os.ReadFile(brokenFile)
	if err != nil || !bytes.Equal(afterBroken, brokenJSON) {
		t.Fatal("failed migration overwrote invalid legacy config file")
	}

	// Load and migrate all valid 3.1.x configs.
	migratedHost, err := readConfig(hostDir, "", 0)
	if err != nil {
		t.Fatalf("failed to migrate 3.1.x host config: %v", err)
	}
	if len(migratedHost.Members) != 3 ||
		!migratedHost.Members[acctAdminBase.Local.ID].Manage ||
		!migratedHost.Members[inviteAdminBase.Local.ID].Manage ||
		migratedHost.Members[accessOnlyBase.Local.ID].Manage {
		t.Fatalf("host migration did not preserve member permissions: %+v", migratedHost.Members)
	}

	migratedAcctAdmin, err := readConfig(acctAdminDir, "", 0)
	if err != nil || migratedAcctAdmin.Parent == nil || !migratedAcctAdmin.Parent.Manage || migratedAcctAdmin.Parent.Token != acctAdminToken {
		t.Fatalf("failed to migrate 3.1.x account-admin member: err=%v parent=%+v", err, migratedAcctAdmin.Parent)
	}
	migratedInviteAdmin, err := readConfig(inviteAdminDir, "", 0)
	if err != nil || migratedInviteAdmin.Parent == nil || !migratedInviteAdmin.Parent.Manage || migratedInviteAdmin.Parent.Token != inviteAdminToken {
		t.Fatalf("failed to migrate 3.1.x invite-admin member: err=%v parent=%+v", err, migratedInviteAdmin.Parent)
	}
	migratedAccessOnly, err := readConfig(accessOnlyDir, "", 0)
	if err != nil || migratedAccessOnly.Parent == nil || migratedAccessOnly.Parent.Manage || !migratedAccessOnly.Share || migratedAccessOnly.Parent.Token != accessOnlyToken {
		t.Fatalf("failed to migrate 3.1.x access-only member: err=%v parent=%+v", err, migratedAccessOnly.Parent)
	}

	for _, dir := range []string{hostDir, acctAdminDir, inviteAdminDir, accessOnlyDir} {
		raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, obsolete := range []string{"\"Account\"", "ViaAccount", "StoredKey", "ServerKey", "lab-01-legacy"} {
			if bytes.Contains(raw, []byte(obsolete)) {
				t.Fatalf("migrated config in %s retained obsolete 3.1.x field %q", dir, obsolete)
			}
		}
	}

	// Boot migrated host and all three migrated members over loopback to verify live reconnection and permissions.
	host := newController(hostDir, migratedHost)
	t.Cleanup(host.close)
	acctAdmin := newController(acctAdminDir, migratedAcctAdmin)
	t.Cleanup(acctAdmin.close)
	inviteAdmin := newController(inviteAdminDir, migratedInviteAdmin)
	t.Cleanup(inviteAdmin.close)
	accessOnly := newController(accessOnlyDir, migratedAccessOnly)
	t.Cleanup(accessOnly.close)

	for _, c := range []*controller{host, acctAdmin, inviteAdmin, accessOnly} {
		runTestApp(t, c)
	}

	eventually(t, func() bool {
		hs := host.state()
		d1, ok1 := qrGroupDeviceByID(hs.Devices, acctAdminBase.Local.ID)
		d2, ok2 := qrGroupDeviceByID(hs.Devices, inviteAdminBase.Local.ID)
		d3, ok3 := qrGroupDeviceByID(hs.Devices, accessOnlyBase.Local.ID)
		return acctAdmin.state().Online && inviteAdmin.state().Online && accessOnly.state().Online &&
			ok1 && ok2 && ok3 && d1.Online && d1.Ready && d2.Online && d2.Ready && d3.Online && d3.Ready &&
			len(hs.Lanes) == 2
	})

	hs := host.state()
	d1, _ := qrGroupDeviceByID(hs.Devices, acctAdminBase.Local.ID)
	d2, _ := qrGroupDeviceByID(hs.Devices, inviteAdminBase.Local.ID)
	d3, _ := qrGroupDeviceByID(hs.Devices, accessOnlyBase.Local.ID)
	if !d1.Controllable || !d2.Controllable || d3.Controllable {
		t.Fatalf("live Controllable flags mismatch after 3.1.x migration: d1=%v d2=%v d3=%v",
			d1.Controllable, d2.Controllable, d3.Controllable)
	}
	if !acctAdmin.state().Manage || !inviteAdmin.state().Manage || accessOnly.state().Manage {
		t.Fatal("live member Manage permissions mismatch after 3.1.x migration")
	}
	if len(acctAdmin.state().Domains) == 0 || len(inviteAdmin.state().Domains) == 0 || len(accessOnly.state().Domains) != 0 {
		t.Fatal("domain list visibility mismatch on migrated members")
	}

	// Migrated access-only member still cannot control the host, whereas migrated admin members can.
	reject(t, accessOnly, command{Op: "mode", Mode: "local"})
	reject(t, accessOnly, command{Op: "select", ID: accessOnlyBase.Local.ID})

	ok(t, acctAdmin, command{Op: "mode", Mode: "local"})
	eventually(t, func() bool { return host.state().Mode == "local" })

	ok(t, inviteAdmin, command{Op: "select", ID: accessOnlyBase.Local.ID})
	accessOnly.notify()
	eventually(t, func() bool {
		return host.state().Mode == "pool" && host.state().Target == accessOnlyBase.Local.ID && accessOnly.state().Enabled
	})
}
