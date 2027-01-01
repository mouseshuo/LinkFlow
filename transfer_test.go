package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

const transferDest = "download.invalid:80"

// Larger than both a bridge buffer and the initial yamux stream window.
var transferBody = bytes.Repeat([]byte("LinkFlow\x00\xff\r\n"), 25001)

type transferOrigin struct {
	dials atomic.Int64
}

func (o *transferOrigin) start(t *testing.T, name string) *controller {
	t.Helper()
	a := testApp(t, name)
	a.dial = func(_ context.Context, dest, source string) (net.Conn, error) {
		id := o.dials.Add(1)
		if dest != transferDest || source != "" {
			return nil, fmt.Errorf("unexpected destination %q or source %q", dest, source)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			server.SetDeadline(time.Now().Add(15 * time.Second))
			r := bufio.NewReader(server)
			for {
				req, err := http.ReadRequest(r)
				if err != nil {
					return
				}
				req.Body.Close()
				if req.Method != "GET" || req.Host != dest || req.RequestURI != "/file?part=1" {
					return
				}
				_, err = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nX-Exit: %s\r\nX-Dial: %d\r\n\r\n", len(transferBody), name, id)
				if err != nil {
					return
				}
				if _, err := server.Write(transferBody); err != nil || req.Close {
					return
				}
			}
		}()
		return client, nil
	}
	l, err := a.startProxy(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	runTestApp(t, a)
	return a
}

func transferHTTP(t *testing.T, c net.Conn, r *bufio.Reader, method, uri, dest string, status int) *http.Response {
	t.Helper()
	if _, err := fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: %s\r\n\r\n", method, uri, dest); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(r, &http.Request{Method: method})
	if err != nil {
		t.Fatalf("%s %s: %v", method, uri, err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s %s: got %s, want %d", method, uri, resp.Status, status)
	}
	return resp
}

// Use the same synthetic HTTP origin for plain GET and both tunnel protocols.
// Two requests on each tunnel must reach the very same origin connection.
func (o *transferOrigin) fetch(t *testing.T, proxy, protocol string, private bool) string {
	t.Helper()
	before := o.dials.Load()
	c, err := net.DialTimeout("tcp4", proxy, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(8 * time.Second))
	r := bufio.NewReader(c)
	dest, status := transferDest, http.StatusOK
	if private {
		dest, status = "192.168.10.7:80", http.StatusForbidden
	}
	uri, requests := "/file?part=1", 2
	switch protocol {
	case "SOCKS5":
		if _, err := c.Write([]byte{5, 1, 0}); err != nil {
			t.Fatal(err)
		}
		var greeting [2]byte
		if _, err := io.ReadFull(r, greeting[:]); err != nil || greeting != [2]byte{5, 0} {
			t.Fatalf("SOCKS5 negotiation: %x, %v", greeting, err)
		}
		host, _, _ := net.SplitHostPort(dest)
		request := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
		want := byte(0)
		if private {
			request = append([]byte{5, 1, 0, 1}, net.ParseIP(host).To4()...)
			want = 2
		}
		if _, err := c.Write(append(request, 0, 80)); err != nil {
			t.Fatal(err)
		}
		var reply [10]byte
		if _, err := io.ReadFull(r, reply[:]); err != nil || !bytes.Equal(reply[:4], []byte{5, want, 0, 1}) {
			t.Fatalf("SOCKS5 %s: %x, %v", dest, reply, err)
		}
	case "CONNECT":
		transferHTTP(t, c, r, "CONNECT", dest, dest, status)
	case "GET":
		uri, requests = "http://"+dest+uri, 1
	default:
		t.Fatalf("unknown protocol %q", protocol)
	}
	if private {
		if protocol == "GET" {
			transferHTTP(t, c, r, "GET", uri, dest, status).Body.Close()
		}
		if o.dials.Load() != before {
			t.Fatalf("%s reached an exit for %s", protocol, dest)
		}
		return ""
	}

	var owner string
	for range requests {
		resp := transferHTTP(t, c, r, "GET", uri, dest, http.StatusOK)
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(transferBody)+1)))
		resp.Body.Close()
		if err != nil || !bytes.Equal(body, transferBody) {
			t.Fatalf("%s payload mismatch (%d bytes): %v", protocol, len(body), err)
		}
		exit := resp.Header.Get("X-Exit")
		if exit == "" || owner != "" && exit != owner {
			t.Fatalf("%s inconsistent exit: %q -> %q", protocol, owner, exit)
		}
		if id := resp.Header.Get("X-Dial"); id != fmt.Sprint(before+1) || o.dials.Load() != before+1 {
			t.Fatalf("%s expected one dial per stream, got dial %s, count %d -> %d", protocol, id, before, o.dials.Load())
		}
		owner = exit
	}
	return owner
}

func TestTransferMultiExit(t *testing.T) {
	var origin transferOrigin
	host := origin.start(t, "Host")
	target := origin.start(t, "Target")
	first := origin.start(t, "First")
	second := origin.start(t, "Second")
	addr := freeAddress(t)
	for _, member := range []*controller{target, first, second} {
		code := ok(t, host, command{Op: "invite", Address: addr})
		ok(t, member, command{Op: "join", Invite: code, Share: member != target})
	}
	targetID := target.state().LocalID
	eventually(t, func() bool {
		s := host.state()
		return len(s.Lanes) == 3 && ready(s, targetID) && ready(s, first.state().LocalID) && ready(s, second.state().LocalID)
	})
	ok(t, host, command{Op: "select", ID: targetID})
	eventually(t, func() bool {
		target.notify()
		s := target.state()
		return s.Enabled && s.Target == targetID && s.Pending == "" && host.state().Target == targetID
	})

	// Wait for stream teardown so every new request starts with idle exits.
	checkPool := func(t *testing.T, proxy, protocol string, names ...string) {
		t.Helper()
		seen := map[string]bool{}
		for range names {
			eventually(t, func() bool { return host.state().Connections == 0 })
			seen[origin.fetch(t, proxy, protocol, false)] = true
		}
		for _, name := range names {
			if !seen[name] {
				t.Fatalf("%s missing exit %s, got %v", protocol, name, seen)
			}
		}
	}
	for _, protocol := range []string{"SOCKS5", "CONNECT", "GET"} {
		t.Run(protocol, func(t *testing.T) {
			checkPool(t, target.proxy, protocol, "Host", "First", "Second")
			origin.fetch(t, target.proxy, protocol, true)
		})
	}

	t.Run("PerFileAttribution", func(t *testing.T) {
		counters := newTransferTotals(target.state().Lanes)
		h := target.fileClient()
		h.Transport = trackedTransport{h.Transport, counters}
		defer h.CloseIdleConnections()
		wanted := map[string]int64{}
		for range 6 {
			eventually(t, func() bool { return host.state().Connections == 0 })
			resp, err := h.Get("http://" + transferDest + "/file?part=1")
			if err != nil {
				t.Fatal(err)
			}
			n, err := io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if err != nil || n != int64(len(transferBody)) {
				t.Fatal("transfer failed", err)
			}
			wanted[resp.Header.Get("X-Exit")] += n
		}
		got := counters.snapshot()
		if len(got) != 3 {
			t.Fatalf("expected three contributing paths, got %+v", got)
		}
		for _, v := range got {
			if v.Bytes != wanted[v.Name] || v.Bytes == 0 {
				t.Fatalf("wrong body accounting: %+v, origin recorded %v", got, wanted)
			}
		}
	})

	t.Run("NonTarget", func(t *testing.T) {
		if via := origin.fetch(t, first.proxy, "GET", false); via != "First" {
			t.Fatalf("unselected member used %s", via)
		}
		// Also check host-side authorization independently of the local proxy.
		first.mu.Lock()
		p := first.parent
		first.mu.Unlock()
		if p == nil || p.session.IsClosed() {
			t.Fatal("missing live session for authorization check")
		}
		before := origin.dials.Load()
		if c, err := remoteDial(p.session, "open", transferDest); err == nil {
			c.Close()
			t.Fatal("host accepted an open from a non-target member")
		}
		if origin.dials.Load() != before || p.session.IsClosed() {
			t.Fatal("denied stream reached an exit or lost the session")
		}
	})

	ok(t, first, command{Op: "share", Share: false})
	eventually(t, func() bool {
		s := host.state()
		return len(s.Lanes) == 2 && ready(s, first.state().LocalID)
	})
	checkPool(t, target.proxy, "CONNECT", "Host", "Second")

	ok(t, host, command{Op: "forget", ID: targetID})
	eventually(t, func() bool {
		s := host.state()
		return s.Target == s.HostID && s.Pending == "" && s.Mode == "off" && !s.Enabled && !target.state().Online && !target.state().Enabled
	})
	if via := origin.fetch(t, host.proxy, "GET", false); via != "Host" {
		t.Fatalf("disconnect unexpectedly changed host routing to %s", via)
	}
	ok(t, host, command{Op: "select", ID: host.state().HostID})
	eventually(t, func() bool { return host.state().Enabled })
	checkPool(t, host.proxy, "GET", "Host", "Second")
}
