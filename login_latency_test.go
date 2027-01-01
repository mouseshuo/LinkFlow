package main

import (
	"crypto/tls"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// Delay just the client's second application write, after TLS is established.
// This emulates a slow login without changing the verifier or workload.
type lateProofConn struct {
	net.Conn
	remaining int
	pause     time.Duration
}

func (s *lateProofConn) Write(p []byte) (int, error) {
	if s.remaining > 0 {
		s.remaining--
		if s.remaining == 0 {
			time.Sleep(s.pause)
		}
	}
	return s.Conn.Write(p)
}
func TestLoginProofWindow(t *testing.T) {
	for _, tc := range []struct {
		title   string
		delay   time.Duration
		success bool
	}{
		{"slow device", 9 * time.Second, true},
		{"expired proof", proofTimeout + 2*time.Second, false},
	} {
		t.Run(tc.title, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				host := testApp(t, "Studio")
				const name = "slow-lab"
				password := randText(18)
				verifier, err := credentials(name, password, randText(24))
				if err != nil {
					t.Fatal(err)
				}
				host.cfg.Account = &accountRecord{Name: name, Credentials: verifier}
				serverCfg, err := host.cfg.serverTLS()
				if err != nil {
					t.Fatal(err)
				}
				clientCfg, err := clientTLS(host.cfg.Certificate)
				if err != nil {
					t.Fatal(err)
				}
				peer, err := createIdentity("Mobile")
				if err != nil {
					t.Fatal(err)
				}
				left, right := net.Pipe()
				barrier := make(chan struct{})
				go func() { defer close(barrier); host.handshake(nil, tls.Server(left, serverCfg)) }()
				delayed := &lateProofConn{Conn: right, pause: tc.delay}
				client := tls.Client(delayed, clientCfg)
				if err = client.Handshake(); err != nil {
					t.Fatal(err)
				}
				delayed.remaining = 2
				client.SetDeadline(time.Now().Add(6 * time.Second))
				reply, err := authenticate(client, wire{Kind: "login", Who: peer.Local, Account: name, password: password})
				right.Close()
				<-barrier
				if delayed.remaining != 0 {
					t.Fatal("login never reached response")
				}
				if tc.success != (err == nil && reply.OK) {
					t.Fatalf("delay %s: response %t, error %v", tc.delay, reply.OK, err)
				}
				if (len(host.cfg.Members) == 1) != tc.success {
					t.Fatal("unexpected registration state")
				}
				if host.auth.pending != 0 {
					t.Fatal("login admission slot was not released")
				}
			})
		})
	}
}
func TestLoginHandshakeCapacity(t *testing.T) {
	var limit loginLimit
	for range 8 {
		if !limit.enter() {
			t.Fatal("early limit")
		}
	}
	if limit.enter() {
		t.Fatal("slow login used a slot reserved for reconnects")
	}
	limit.leave()
	if !limit.enter() {
		t.Fatal("released slot unavailable")
	}
	if accountAction("check") || accountAction("invite") || !accountAction("login") || !accountAction("password") {
		t.Fatal("unexpected timeout policy")
	}
}
