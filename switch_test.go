package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

const switchTestUID = "offline_test_only_12345"

func TestSwitchConfig(t *testing.T) {
	t.Setenv("LINKFLOW_BEMFA_UID", switchTestUID)
	a := testApp(t, "Switch")
	path := filepath.Join(t.TempDir(), "switch.json")
	read := func(data string) (switchOptions, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return readSwitch(path)
	}
	opt, err := readSwitch("")
	if err != nil || opt != (switchOptions{}) || a.startSwitch(opt) != nil || a.state().Bridge != (bridgeView{}) {
		t.Fatal("switch should be disabled by default even with an environment UID")
	}
	const valid = `{"enabled":true,"broker":"Lab.Bemfa.com","topic":"Desk006","target":"router"}`
	opt, err = read(strings.Replace(valid, "true", "false", 1))
	if err != nil || opt != (switchOptions{}) {
		t.Fatal("disabled configuration retained settings")
	}
	opt, err = read("\ufeff" + valid)
	if err != nil || opt != (switchOptions{true, "lab.bemfa.com", "Desk006", "router", switchTestUID}) {
		t.Fatal("valid configuration rejected")
	}
	opts := connectionOptions(opt)
	if len(opts.Servers) != 1 || opts.Servers[0].String() != "ssl://lab.bemfa.com:9503" ||
		opts.TLSConfig.ServerName != opt.Broker || opts.TLSConfig.InsecureSkipVerify || opts.TLSConfig.MinVersion < tls.VersionTLS12 {
		t.Fatal("invalid TLS settings")
	}
	// Even an erroneous acceptance of the unpaired device must not start a connection.
	a.cancel()
	if a.startSwitch(opt) == nil {
		t.Fatal("unpaired target accepted")
	}
	a.cfg.Parent = &registration{}
	opt.Target = a.cfg.Local.ID
	if a.startSwitch(opt) == nil {
		t.Fatal("member started switch")
	}
	withUID := strings.TrimSuffix(valid, "}") + `,"uid":"` + switchTestUID + `"}`
	for name, data := range map[string]string{
		"null": "null", "unknown": `{"password":"` + switchTestUID + `"}`,
		"duplicate": strings.Replace(valid, "{", `{"Enabled":false,`, 1),
		"null uid":  strings.Replace(valid, "{", `{"UID":null,`, 1),
		"trailing":  valid + "{}", "oversize": valid + strings.Repeat(" ", 8192),
		"wrong type": strings.Replace(valid, "true", `"true"`, 1),
		"domain":     strings.Replace(valid, "Lab.Bemfa.com", "fakebemfa.com", 1),
		"url":        strings.Replace(valid, "Lab.", "user@lab.", 1),
		"port":       strings.Replace(valid, ".com", ".com:1883", 1),
		"topic":      strings.Replace(valid, "Desk006", "Desk005", 1),
		"wildcard":   strings.Replace(valid, "Desk", "Desk/#", 1),
		"target":     strings.Replace(valid, "router", "a/b", 1),
		"bad uid":    strings.Replace(withUID, switchTestUID, switchTestUID+"!", 1),
	} {
		if got, err := read(data); err == nil || got != (switchOptions{}) || strings.Contains(err.Error(), switchTestUID) {
			t.Errorf("%s: accepted invalid input or exposed credentials", name)
		}
	}
	t.Setenv("LINKFLOW_BEMFA_UID", "")
	if _, err := read(valid); err == nil {
		t.Fatal("missing UID accepted")
	}
	if got, err := read(withUID); err != nil || got.UID != switchTestUID {
		t.Fatal("private UID rejected")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := readSwitch(path); err == nil {
			t.Fatal("world-readable configuration accepted")
		}
	}
}

// Run the production Paho session against a single loopback socket. The
// certificate and the client ID belong only to this test.
func switchBroker(t *testing.T, trusted bool) (*controller, net.Conn, <-chan bool) {
	t.Helper()
	t.Setenv("all_proxy", "")
	a := testApp(t, "Switch")
	o := switchOptions{Enabled: true, Broker: serverName, Topic: "Desk006", Target: a.cfg.Local.ID, UID: switchTestUID}
	server, err := a.cfg.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ln.SetDeadline(time.Now().Add(5 * time.Second))
	opts := connectionOptions(o)
	opts.Servers[0].Host = ln.Addr().String()
	opts.TLSConfig.RootCAs = x509.NewCertPool()
	if trusted {
		opts.TLSConfig.RootCAs.AddCert(server.Certificates[0].Leaf)
	}
	b := &linkSwitch{target: o.Target, send: func(c command) error {
		_, err := a.ctrl(c)
		return err
	}}
	done := make(chan bool, 1)
	go func() {
		done <- a.switchSession(o, b, opts)
		close(done)
	}()
	t.Cleanup(func() {
		a.cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("switch session did not stop")
		}
	})
	raw, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	raw.SetDeadline(time.Now().Add(20 * time.Second))
	conn := tls.Server(raw, server)
	if err := conn.Handshake(); (err == nil) != trusted {
		t.Fatalf("unexpected TLS handshake result: %v", err)
	}
	return a, conn, done
}

func switchPacket(t *testing.T, conn net.Conn) packets.ControlPacket {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	p, err := packets.ReadPacket(conn)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func switchSubscribe(t *testing.T, conn net.Conn, code byte) {
	t.Helper()
	c, ok := switchPacket(t, conn).(*packets.ConnectPacket)
	if !ok || c.ProtocolVersion != 4 || !c.CleanSession || c.ClientIdentifier != switchTestUID || c.UsernameFlag || c.PasswordFlag || c.WillFlag {
		t.Fatal("unexpected MQTT CONNECT")
	}
	if err := packets.NewControlPacket(packets.Connack).Write(conn); err != nil {
		t.Fatal(err)
	}
	sub, ok := switchPacket(t, conn).(*packets.SubscribePacket)
	if !ok || sub.MessageID == 0 || len(sub.Topics) != 1 || sub.Topics[0] != "Desk006" || !bytes.Equal(sub.Qoss, []byte{0}) {
		t.Fatal("unexpected MQTT SUBSCRIBE")
	}
	ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
	ack.MessageID, ack.ReturnCodes = sub.MessageID, []byte{code}
	if err := ack.Write(conn); err != nil {
		t.Fatal(err)
	}
}

func TestSwitchRejectConnection(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		a, conn, done := switchBroker(t, trusted)
		if trusted {
			switchSubscribe(t, conn, 0x80)
		}
		select {
		case ok := <-done:
			if ok || a.state().Bridge.Connected {
				t.Fatal("failed TLS or SUBACK reported as connected")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("session continued after TLS or subscription rejection")
		}
	}
}

func TestSwitchMQTT(t *testing.T) {
	a, conn, done := switchBroker(t, true)
	switchSubscribe(t, conn, 0)
	report := func(want string) {
		t.Helper()
		p, ok := switchPacket(t, conn).(*packets.PublishPacket)
		if !ok || p.TopicName != "Desk006/up" || p.Qos != 0 || p.Retain || string(p.Payload) != want {
			t.Fatalf("expected non-retained Desk006/up %q", want)
		}
		if s := a.state(); !s.Bridge.Connected || s.Bridge.Active != (want == "on") {
			t.Fatal("dashboard disagrees with MQTT")
		}
	}
	publish := func(topic, value string, retain, dup bool) {
		t.Helper()
		p := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
		p.TopicName, p.Payload, p.Retain, p.Dup = topic, []byte(value), retain, dup
		if err := p.Write(conn); err != nil {
			t.Fatal(err)
		}
	}
	report("off")
	for _, data := range []string{"ON", "On", "on ", " on", "on\n", "on\x00", "off ", "OFF", "1", "", switchTestUID} {
		publish("Desk006", data, false, false)
	}
	publish("Desk006/up", "on", false, false)
	publish("Desk006", "on", true, false)
	publish("Desk006", "on", false, true)
	publish("Desk006", "off", false, false)
	report("off")
	if s := a.state(); s.Revision != 0 || len(s.Events) != 1 {
		t.Fatal("unexpected command reached the controller")
	}
	publish("Desk006", "on", false, false)
	eventually(t, func() bool { return a.state().Mode == "pool" })
	// While the local input is pending, no new broker status is published.
	if v := a.state(); !v.Busy || v.Bridge.Active || v.Devices[0].Active {
		t.Fatal("unconfirmed redirector marked active")
	}
	a.refreshInput(true)
	report("on")
	publish("Desk006", "off", false, false)
	eventually(t, func() bool { return a.state().Mode == "off" })
	a.refreshInput(false)
	report("off")
	if s := a.state(); s.Mode != "off" || s.Revision != 2 {
		t.Fatal("original mode not restored")
	}
	data, err := json.Marshal(a.state())
	if err != nil || bytes.Contains(data, []byte(switchTestUID)) || bytes.Contains(a.eventsCSV(), []byte(switchTestUID)) {
		t.Fatal("credentials in status or events")
	}
	a.cancel()
	if _, ok := switchPacket(t, conn).(*packets.DisconnectPacket); !ok {
		t.Fatal("unclean MQTT shutdown")
	}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("successful session returned failure")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session did not exit")
	}
}

func TestSwitchRestore(t *testing.T) {
	for _, mode := range []string{"off", "local", "rules", "pool"} {
		t.Run(mode, func(t *testing.T) {
			s := snapshot{Online: true, Manage: true, Target: "old", Mode: mode, Revision: 3,
				Devices: []device{
					{identity: identity{ID: "old"}, Online: true, Ready: true},
					{identity: identity{ID: "router"}, Online: true, Ready: true},
				}}
			var calls []command
			b := linkSwitch{target: "router", send: func(c command) error {
				if c.expect == nil || *c.expect != selected(s) {
					t.Fatal("missing guard against concurrent manual changes")
				}
				calls = append(calls, c)
				return nil
			}}
			b.apply(s, "on")
			if len(calls) != 1 || calls[0].Op != "select" || calls[0].ID != "router" {
				t.Fatal("did not select configured target")
			}
			s.Pending, s.Mode, s.Revision = "router", "pool", 4
			b.apply(s, "off")
			if len(calls) != 1 || b.actual(s) {
				t.Fatal("acted on pending selection")
			}
			s.Pending, s.Target, s.Devices[1].Active = "", "router", true
			b.apply(s, "")
			b.apply(s, "off")
			if len(calls) != 2 {
				t.Fatal("expected exactly one deferred restore")
			}
			c := calls[1]
			if mode == "pool" {
				if c.Op != "select" || c.ID != "old" {
					t.Fatal("original pool target lost")
				}
			} else if c.Op != "mode" || c.Mode != mode {
				t.Fatal("original mode lost")
			}
		})
	}
}

func TestSwitchOwnership(t *testing.T) {
	for _, scenario := range []string{"offline", "not ready", "manual", "same selection", "disconnect", "old offline", "host lost", "permission lost", "newer on", "select failed", "restore failed", "classic"} {
		t.Run(scenario, func(t *testing.T) {
			s := snapshot{Online: true, Manage: true, Mode: "pool", Target: "old", Devices: []device{
				{identity: identity{ID: "old"}, Online: true, Ready: true},
				{identity: identity{ID: "router"}, Online: true, Ready: true},
			}}
			if scenario == "classic" {
				s.Profile = "classic"
			}
			calls := 0
			b := linkSwitch{target: "router", send: func(c command) error {
				calls++
				if scenario == "select failed" || scenario == "restore failed" && calls == 2 {
					return errors.New(switchTestUID)
				}
				return nil
			}}
			apply := func(op string) {
				if strings.Contains(b.apply(s, op), switchTestUID) {
					t.Fatal("raw command error exposed")
				}
			}
			s.Devices[1].Online = scenario != "offline"
			s.Devices[1].Ready = scenario != "not ready"
			apply("on")
			if !s.Devices[1].Online || !s.Devices[1].Ready {
				if calls != 0 {
					t.Fatal("selected unavailable device")
				}
				return
			}
			if scenario == "newer on" {
				s.Busy = true
				apply("off")
				apply("on")
				s.Busy = false
			}
			s.Target, s.Devices[1].Active = "router", true
			if s.Profile != "classic" {
				s.Revision++
			}
			want := 1
			switch scenario {
			case "manual":
				s.Target = "old"
				s.Revision++
			case "same selection":
				s.Revision++
			case "disconnect":
				s.Devices[1].Online = false
				if b.actual(s) {
					t.Fatal("offline target reported active")
				}
			case "old offline":
				s.Devices[0].Online = false
			case "host lost":
				s.Online = false
			case "permission lost":
				s.Manage = false
			case "classic", "restore failed":
				want = 2
			}
			apply("")
			s.Online, s.Manage, s.Devices[1].Online = true, true, true
			if scenario != "newer on" {
				apply("off")
			}
			apply("")
			if calls != want {
				t.Fatalf("got %d control calls, want %d", calls, want)
			}
		})
	}
}
