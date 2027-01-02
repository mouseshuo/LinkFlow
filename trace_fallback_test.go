package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Model a host that logged a connected stream, then lost the confirmation.
// Only the second, unattributed connection can deliver the HTTP body.
func TestTraceLostNativeAck(t *testing.T) {
	a, _ := unifiedTestHost(t)
	d := a.desktop
	engine := d.engine
	engine.traces, engine.traceHost = a.traces, d
	serverTLS, err := a.cfg.serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	engine.legacy.address = listener.Addr().String()
	engine.legacy.tls, err = clientTLS(a.cfg.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	d.pool.refreshed = time.Now()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "actual")
	}))
	defer origin.Close()
	engine.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", origin.Listener.Addr().String())
	}

	// Only accept one start, a stream and one stop. No listener is shared
	// with a user's running UI or a real system service.
	done := make(chan error, 1)
	go func() {
		var id, session string
		for _, op := range []string{"start", "open", "stop"} {
			c, e := listener.Accept()
			if e != nil {
				done <- e
				return
			}
			c.SetDeadline(time.Now().Add(3 * time.Second))
			line, e := bufio.NewReader(c).ReadString('\n')
			if e != nil {
				c.Close()
				done <- e
				return
			}
			fields := strings.Split(strings.TrimSpace(line), "|")
			r := traceReport{NativeLanes: 5}
			switch {
			case op == "start" && len(fields) == 7 && fields[3] == "group-trace" && fields[6] == "start":
				session = fields[5]
				r.Session, r.Active = session, true
			case op == "open" && len(fields) == 9 && fields[3] == "group-file" && fields[7] == session:
				id = fields[8]
				c.Close() // No ack. No HTTP data was forwarded on this socket.
				continue
			case op == "stop" && len(fields) == 7 && fields[3] == "group-trace" && fields[5] == session && fields[6] == "stop":
				r.Session = session
				r.Rows = []traceRow{{Kind: "native", ID: id, Path: "wifi", Lane: "e1", End: "client-eof"}}
			default:
				c.Close()
				done <- io.ErrUnexpectedEOF
				return
			}
			e = json.NewEncoder(c).Encode(r)
			c.Close()
			if e != nil {
				done <- e
				return
			}
		}
		done <- nil
	}()
	start, err := a.traceAction(t.Context(), "trace-start")
	if err != nil || !start.Native {
		t.Fatal("fixture did not start", err, start.NativeError)
	}
	if err = engine.startFile(downloadRequest{Name: "actual.bin", Workers: 1}, "http://1.1.1.1/data", t.TempDir(), engine.fileClient()); err != nil {
		t.Fatal(err)
	}
	waitDownload(t, engine.download.done)
	report, err := a.traceAction(t.Context(), "trace-stop")
	if err != nil || report.NativeState != "stopped" || len(report.Rows) != 3 {
		t.Fatal("stop", err, report)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, r := range report.Rows {
		if r.Kind == "http" {
			if r.Written != 6 || r.RX != 6 || r.Path != "system-fallback" || r.Lane != "unknown" || r.TriedLane != "e1" || r.End != "ok" {
				t.Fatal(r)
			}
			return
		}
	}
	t.Fatal("no HTTP record")
}
