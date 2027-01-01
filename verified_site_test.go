package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/segments"
)

func TestVerifiedSiteLifetime(t *testing.T) {
	const addr = "93.184.216.34"
	now := time.Now()
	makeReq := func(url string) *http.Request {
		r, err := http.NewRequest("GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Range", "bytes=0-0")
		return r
	}
	r := makeReq("https://files.example.com/file")
	var site verifiedSite
	plan := site.plan(r, now)
	if plan.ip != "" || plan.dest != "files.example.com:443" {
		t.Fatal("initial request supplied an address")
	}
	s := &http.Response{StatusCode: http.StatusPartialContent, TLS: &tls.ConnectionState{ServerName: "files.example.com", HandshakeComplete: true}}
	r.Header.Set("If-Range", "\"ok\"")
	site.observe(plan, s, addressInfo{ip: addr}, now)
	if site.plan(r, now).ip != "" {
		t.Fatal("accepted unverified peer")
	}
	s.TLS.VerifiedChains = [][]*x509.Certificate{{{}}}
	site.observe(plan, s, addressInfo{ip: "192.168.3.1"}, now)
	site.observe(plan, s, addressInfo{ip: addr, reused: true}, now)
	s.TLS.ServerName = "other.example.com"
	site.observe(plan, s, addressInfo{ip: addr}, now)
	if site.plan(r, now).ip != "" {
		t.Fatal("unexpected address source")
	}
	s.TLS.ServerName = "files.example.com"
	s.StatusCode = http.StatusFound
	site.observe(plan, s, addressInfo{ip: addr}, now)
	if site.plan(r, now).ip != "" {
		t.Fatal("redirect provided an address")
	}
	s.StatusCode = http.StatusPartialContent
	site.observe(plan, s, addressInfo{ip: addr}, now)
	if site.plan(r, now).ip != "" {
		t.Fatal("unconfirmed file target supplied an address")
	}
	if site.match(plan.dest, now).ip != addr {
		t.Fatal("missing verified endpoint")
	}
	if site.match(plan.dest, now.Add(91*time.Second)).ip != "" {
		t.Fatal("address did not expire")
	}
	for _, url := range []string{"https://other.example.com/file", "https://files.example.com:8443/file", "http://files.example.com:443/file"} {
		other := makeReq(url)
		other.Header.Set("If-Range", "\"ok\"")
		if site.plan(other, now).ip != "" {
			t.Fatal("another site used the address")
		}
	}
	r.Header.Del("If-Range")
	if site.plan(r, now).ip != "" {
		t.Fatal("unexpected fallback for an unconditional request")
	}
	if site.match(plan.dest, now).ip != "" {
		t.Fatal("previous probe survived an unconditional retry")
	}
	site.observe(plan, s, addressInfo{ip: addr}, now)
	redirected := makeReq("https://files.example.com/changed")
	site.plan(redirected, now)
	if site.match(plan.dest, now).ip != "" {
		t.Fatal("a redirect to a legacy exit kept a previous probe's IP")
	}
	site.observe(plan, s, addressInfo{ip: addr}, now)
	old := site.match(plan.dest, now)
	site.fail(old)
	if site.match(plan.dest, now).ip != addr {
		t.Fatal("the failed request never used a compatibility address")
	}
	site.observe(plan, s, addressInfo{ip: addr}, now.Add(2*time.Second))
	old.used.Store(true)
	site.fail(old)
	if site.match(plan.dest, now).ip != addr {
		t.Fatal("an old failure removed a newer result")
	}
	current := site.match(plan.dest, now)
	current.used.Store(true)
	site.fail(current)
	if site.match(plan.dest, now).ip != "" {
		t.Fatal("failed attempt kept using the address")
	}
	site.clear()
	if site.dest != "" || site.ip != "" {
		t.Fatal("address information outlived its transfer")
	}
}

// All sockets in this test terminate at an isolated loopback HTTPS server.
// The synthetic remote address models a normal public origin. The two
// topologies check both a local and a remote exit with a fake-IP resolver.
func TestVerifiedFileAcrossGroup(t *testing.T) {
	const ip = "93.184.216.34"
	const addr = "example.com:443"
	const url = "https://example.com/file.zip"
	body := bytes.Repeat([]byte("independent exits\n"), 160000)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Host != "example.com" || r.TLS.ServerName != "example.com" || r.URL.Path != "/file.zip" {
			t.Error("original HTTPS identity changed")
			http.Error(w, "unexpected request", 400)
			return
		}
		w.Header().Set("ETag", "\"fixed\"")
		http.ServeContent(w, r, "file.zip", time.Time{}, bytes.NewReader(body))
	}))
	defer server.Close()
	if err := server.Certificate().VerifyHostname("example.com"); err != nil {
		t.Fatal(err)
	}
	for _, localVirtual := range []bool{true, false} {
		t.Run(fmt.Sprintf("virtualHost=%t", localVirtual), func(t *testing.T) {
			var fallback atomic.Int32
			newNode := func(name string, virtual bool) *controller {
				node := testApp(t, name)
				node.dial = func(ctx context.Context, dest, source string) (net.Conn, error) {
					if source != "" {
						return nil, fmt.Errorf("unexpected source")
					}
					switch dest {
					case addr:
						if virtual {
							return nil, errVirtualDNS
						}
					case ip + ":443":
						if !virtual {
							t.Error("real DNS was replaced")
							return nil, errProtectedDNS
						}
						fallback.Add(1)
					default:
						return nil, fmt.Errorf("unknown endpoint")
					}
					c, err := (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
					if err != nil {
						return nil, err
					}
					return &assignedConn{Conn: c, address: addressInfo{ip: ip}}, nil
				}
				runTestApp(t, node)
				return node
			}
			host, exit, target := newNode("Coordinator", localVirtual), newNode("Station", !localVirtual), newNode("Mobile", true)
			bind := freeAddress(t)
			for _, n := range []*controller{exit, target} {
				invite := ok(t, host, command{Op: "invite", Address: bind})
				ok(t, n, command{Op: "join", Invite: invite, Share: n == exit})
			}
			targetID := target.state().LocalID
			eventually(t, func() bool { return len(host.state().Lanes) == 2 && ready(host.state(), targetID) })
			ok(t, host, command{Op: "select", ID: targetID})
			eventually(t, func() bool {
				target.notify()
				s := target.state()
				return s.Enabled && s.Target == targetID && s.Pending == "" && len(s.Lanes) == 2
			})
			for _, enable := range []bool{false, true, false} {
				fallback.Store(0)
				counters := newTransferTotals(target.state().Lanes)
				if enable {
					counters.site = &verifiedSite{}
				}
				client := target.fileClient()
				roots := x509.NewCertPool()
				roots.AddCert(server.Certificate())
				client.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
				client.Transport = trackedTransport{client.Transport, counters}
				f, err := os.CreateTemp(t.TempDir(), "download")
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				err = segments.Fetch(ctx, client, url, f, 4, nil)
				cancel()
				client.CloseIdleConnections()
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.Seek(0, 0); err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(f)
				if err != nil || !bytes.Equal(got, body) {
					t.Fatal("wrong assembled content")
				}
				parts := counters.snapshot()
				reused := 0
				var sum int64
				for _, row := range parts {
					sum += row.Bytes
					if row.VerifiedIP {
						reused++
						if (row.Name == "Coordinator") != localVirtual {
							t.Fatal("wrong exit labeled")
						}
					}
				}
				if (fallback.Load() > 0) != enable || (reused == 1) != enable || len(parts) != 1+reused || sum != int64(len(body)) {
					t.Fatalf("opt-in %v: got %+v, fallback attempts %v", enable, parts, fallback.Load())
				}
				for _, n := range []*controller{target, exit, host} {
					b, _ := json.Marshal(n.state())
					if strings.Contains(string(b), ip) || strings.Contains(string(b), "example.com") {
						t.Fatal("site information exposed in dashboard")
					}
				}
			}
			visible := false
			for _, lane := range host.state().Lanes {
				if !lane.Available {
					t.Fatal("a site-specific issue took down the exit")
				}
				visible = visible || lane.DNSIssue == "virtual"
			}
			if !visible {
				t.Fatal("no diagnostic")
			}
		})
	}
}
