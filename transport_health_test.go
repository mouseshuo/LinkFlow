package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/yamux"
)

func TestSavedListenerRecovers(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	addr := busy.Addr().String()
	host, guest := testApp(t, "Host"), testApp(t, "Guest")
	stopped, canceled := testApp(t, "Stopped"), testApp(t, "Canceled")
	token := randText(32)
	host.cfg.Members[guest.cfg.Local.ID] = member{Identity: guest.cfg.Local, Digest: digest(token)}
	guest.cfg.Parent = &registration{ID: host.cfg.Local.ID, Address: addr, Token: token, Certificate: host.cfg.Certificate}
	for _, a := range []*controller{host, stopped, canceled} {
		a.cfg.Listen = addr
		runTestApp(t, a)
		if a.state().Listen != "" {
			t.Fatal("occupied address reported as listening")
		}
	}
	ok(t, stopped, command{Op: "stop-sharing"})
	canceled.close()
	busy.Close()
	runTestApp(t, guest)
	eventually(t, func() bool { return host.state().Listen == addr && guest.state().Online })
	if stopped.state().Listen != "" || canceled.state().Listen != "" {
		t.Fatal("a disabled listener restarted")
	}
	canceled.mu.Lock()
	defer canceled.mu.Unlock()
	if canceled.listenLocked(freeAddress(t)) == nil {
		t.Fatal("shutdown controller accepted a new listener")
	}
}

func TestBridgeActivity(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			client, left := net.Pipe()
			right, origin := net.Pipe()
			defer client.Close()
			defer origin.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				bridgeTCP(left, right)
			}()
			if blocked {
				if _, err := origin.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
				// No reader on client. The write deadline must win over idle.
				time.Sleep(91 * time.Second)
			} else {
				for i := range 10 {
					time.Sleep(time.Minute)
					if _, err := origin.Write([]byte{byte(i)}); err != nil {
						t.Fatal(err)
					}
					var b [1]byte
					if _, err := io.ReadFull(client, b[:]); err != nil || b[0] != byte(i) {
						t.Fatalf("one-way download failed at minute %d: %v", i+1, err)
					}
				}
				time.Sleep(4*time.Minute + time.Second)
			}
			synctest.Wait()
			select {
			case <-done:
			default:
				t.Fatalf("bridge still running, blocked write = %v", blocked)
			}
		})
	}
}

func transportSessions(t *testing.T) (*yamux.Session, *yamux.Session) {
	t.Helper()
	a, b := net.Pipe()
	return sessionPair(t, a, b)
}

func sessionPair(t testing.TB, a, b net.Conn) (*yamux.Session, *yamux.Session) {
	t.Helper()
	opt := muxSettings()
	opt.StreamCloseTimeout = 100 * time.Millisecond
	client, err := yamux.Client(a, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	server, err := yamux.Server(b, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	return client, server
}

func BenchmarkDataStream(b *testing.B) {
	cfg, err := createIdentity("Benchmark")
	if err != nil {
		b.Fatal(err)
	}
	serverTLS, err := cfg.serverTLS()
	if err != nil {
		b.Fatal(err)
	}
	clientCfg, err := clientTLS(cfg.Certificate)
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"raw", "framed"} {
		b.Run(mode, func(b *testing.B) {
			left, right := tcpEndpoints(b)
			left.SetDeadline(time.Time{})
			client, server := sessionPair(b, tls.Client(left, clientCfg), tls.Server(right, serverTLS))
			tx, err := client.OpenStream()
			if err != nil {
				b.Fatal(err)
			}
			rx, err := server.AcceptStream()
			if err != nil {
				b.Fatal(err)
			}
			src, dst := dataStream(tx, mode == "framed"), dataStream(rx, mode == "framed")
			buf := make([]byte, bridgeChunk)
			drained := make(chan int64, 1)
			go func() {
				n, _ := io.CopyBuffer(struct{ io.Writer }{io.Discard}, dst, make([]byte, bridgeChunk))
				drained <- n
			}()
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := src.Write(buf); err != nil {
					b.Fatal(err)
				}
			}
			if err := closeWrite(src); err != nil {
				b.Fatal(err)
			}
			if got := <-drained; got != int64(b.N)*bridgeChunk {
				b.Fatalf("drained %d bytes in %d iterations", got, b.N)
			}
			dst.Close()
			src.Close()
		})
	}
}

func tcpEndpoints(t testing.TB) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.DialTCP("tcp4", nil, l.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	server, err := l.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	client.SetDeadline(time.Now().Add(5 * time.Second))
	return client, server
}

func TestBridgeHalfClose(t *testing.T) {
	a := testApp(t, "Exit")
	client, server := transportSessions(t)
	c, left := tcpEndpoints(t)
	origin, out := tcpEndpoints(t)
	a.cfg.Share = true
	a.parent = &peer{session: server}
	a.dial = func(context.Context, string, string) (net.Conn, error) { return out, nil }
	go a.serveStreams(a.parent, true)
	stream, err := remoteDial(client, "egress", transferDest)
	if err != nil {
		t.Fatal(err)
	}
	remote := &measuredConn{Conn: stream, total: &meter{}, lane: &metric{}}
	remote.total.Active.Add(1)
	remote.lane.Active.Add(1)
	go bridgeTCP(prefetched{left, bufio.NewReader(left)}, remote)
	if _, err = io.WriteString(c, "request"); err != nil {
		t.Fatal(err)
	}
	if err = c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(origin); err != nil || string(got) != "request" {
		t.Fatalf("request or FIN missing: %q, %v", got, err)
	}
	// Outlast the underlying yamux FIN timeout before sending any response.
	time.Sleep(200 * time.Millisecond)
	if remote.total.Active.Load() != 1 {
		t.Fatal("half-close released the route early")
	}
	go func() {
		origin.Write(transferBody)
		origin.CloseWrite()
	}()
	got, err := io.ReadAll(c)
	if err != nil || !bytes.Equal(got, transferBody) {
		t.Fatalf("truncated response after half-close: %d bytes, %v", len(got), err)
	}
	eventually(t, func() bool {
		return len(a.slots) == 0 && client.NumStreams() == 0 && server.NumStreams() == 0 && remote.total.Active.Load() == 0
	})
	if remote.lane.Active.Load() != 0 || remote.total.In.Load() != int64(len(got)) || remote.total.Out.Load() != 7 {
		t.Fatal("incorrect route accounting")
	}
}

func TestBridgeSessionCloseAfterEOF(t *testing.T) {
	client, server := transportSessions(t)
	s, err := client.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	in, err := server.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	origin, out := tcpEndpoints(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridgeTCP(dataStream(in, true), out)
	}()
	if err := closeWrite(dataStream(s, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := origin.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("missing half-close: %v", err)
	}
	// The only remaining pump is waiting on TCP, not reading from yamux.
	client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("idle TCP connection survived session loss")
	}
}

func TestLegacyDataStreams(t *testing.T) {
	t.Run("legacy server", func(t *testing.T) {
		client, server := transportSessions(t)
		go func() {
			s, err := server.AcceptStream()
			if err != nil {
				return
			}
			defer s.Close()
			if _, err = readFrame(s, 12000); err == nil && frame(s, wire{OK: true}) == nil {
				io.WriteString(s, "raw")
			}
		}()
		s, err := remoteDial(client, "egress", transferDest)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if got, err := io.ReadAll(s); err != nil || string(got) != "raw" {
			t.Fatalf("legacy response: %q, %v", got, err)
		}
	})
	t.Run("legacy client", func(t *testing.T) {
		a := testApp(t, "Exit")
		client, server := transportSessions(t)
		origin, out := net.Pipe()
		defer origin.Close()
		a.cfg.Share = true
		a.parent = &peer{session: server}
		a.dial = func(context.Context, string, string) (net.Conn, error) { return out, nil }
		go a.serveStreams(a.parent, true)
		s, err := client.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.SetDeadline(time.Now().Add(3 * time.Second))
		if err = frame(s, wire{Kind: "egress", Address: transferDest}); err != nil {
			t.Fatal(err)
		}
		if resp, err := readFrame(s, 1024); err != nil || !resp.OK || resp.Framed {
			t.Fatalf("legacy negotiation failed: %v", err)
		}
		origin.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err = io.WriteString(origin, "raw"); err != nil {
			t.Fatal(err)
		}
		var buf [3]byte
		if _, err := io.ReadFull(s, buf[:]); err != nil || string(buf[:]) != "raw" {
			t.Fatalf("legacy payload: %q, %v", buf, err)
		}
	})
}

func TestControlAtDataCapacity(t *testing.T) {
	a := testApp(t, "Host")
	client, server := transportSessions(t)
	p := &peer{id: identity{ID: randText(16), Name: "Guest"}, session: server, manage: true}
	a.peers[p.id.ID] = p
	a.cfg.Members[p.id.ID] = member{Identity: p.id, Manage: true}
	a.target, a.mode = p.id.ID, "pool"
	for range cap(a.slots) {
		a.slots <- struct{}{}
	}
	go a.serveStreams(p, false)
	resp, err := request(client, wire{Kind: "status", Ready: true, Active: true})
	if err != nil || !resp.OK || !resp.Want {
		t.Fatalf("heartbeat at capacity: %v", err)
	}
	resp, err = request(client, wire{Kind: "control", Cmd: &command{Op: "mode", Mode: "pool"}})
	if err != nil || !resp.OK {
		t.Fatalf("control at capacity: %v", err)
	}
	client.Close()
	eventually(t, func() bool { return a.state().Target == a.cfg.Local.ID })
}

func TestHeartbeatGrace(t *testing.T) {
	a := testApp(t, "Guest")
	client, server := transportSessions(t)
	p := &peer{id: identity{ID: "host"}, session: client}
	last := time.Now()
	a.parent, a.parentSeen, a.applied = p, last, true
	go func() {
		for _, host := range []string{"", "host", "wrong"} {
			s, err := server.AcceptStream()
			if err != nil {
				return
			}
			if _, err := readFrame(s, 12000); err == nil && host != "" {
				frame(s, wire{OK: true, Want: true, State: &snapshot{HostID: host}})
			}
			s.Close()
		}
	}()
	if !a.syncMember(p) || client.IsClosed() || a.parentSeen != last {
		t.Fatal("a lost response changed the last good state")
	}
	if !a.syncMember(p) || a.parentStatus.HostID != "host" {
		t.Fatal("heartbeat did not recover")
	}
	if a.syncMember(p) || !client.IsClosed() {
		t.Fatal("accepted a mismatched host identity")
	}
	client, _ = transportSessions(t)
	p = &peer{session: client}
	a.parent, a.parentSeen = p, time.Now().Add(-13*time.Second)
	if a.syncMember(p) || !client.IsClosed() {
		t.Fatal("an expired heartbeat kept the route alive")
	}
}
