package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestTraceFileAndPrivacy(t *testing.T) {
	a := testApp(t, "private-machine-name")
	a.mode, a.target, a.applied = "pool", a.cfg.Local.ID, true
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/move" {
			http.Redirect(w, r, "http://hidden.invalid/file?token=sensitive", http.StatusFound)
			return
		}
		w.Header().Set("X-Private", "not-recorded")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		w.Write([]byte("private-payload"))
	}))
	defer origin.Close()
	a.dial = func(ctx context.Context, dest, local string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", origin.Listener.Addr().String())
	}
	if a.traces.current() != nil {
		t.Fatal("capture enabled on startup")
	}
	start, err := a.traceAction(t.Context(), "trace-start")
	if err != nil || !start.Active || start.Native {
		t.Fatal(start, err)
	}
	if _, err = a.traceAction(t.Context(), "trace-start"); err == nil {
		t.Fatal("lost current capture")
	}
	client := a.fileClient()
	if err = a.startFile(downloadRequest{Name: "private.zip", Workers: 1}, "http://hidden.invalid/move?token=sensitive", t.TempDir(), client); err != nil {
		t.Fatal(err)
	}
	waitDownload(t, a.download.done)
	eventually(t, func() bool {
		rows := a.traces.current().report().Rows
		for _, r := range rows {
			if r.End == "in-flight" {
				return false
			}
		}
		return len(rows) >= 5
	})
	r, err := a.traceAction(t.Context(), "trace-stop")
	if err != nil || r.Active || r.Session != start.Session || len(r.Rows) != 5 {
		t.Fatal(r, err)
	}
	data, _ := json.Marshal(r)
	for _, raw := range []string{"hidden.invalid", "token", "sensitive", "private", "not-recorded", a.cfg.Local.ID, "127.0.0.1"} {
		if bytes.Contains(data, []byte(raw)) {
			t.Fatalf("private field in export: %q", raw)
		}
	}
	counts := map[string]int{}
	ids := map[string]string{}
	for _, x := range r.Rows {
		counts[x.Kind]++
		if x.TotalUS < 0 || x.TotalUS < x.LastUS || x.ID == "" {
			t.Fatal(x)
		}
		ids[x.ID] = x.Kind
		switch x.Kind {
		case "file":
			if x.Written != 15 || x.End != "ok" {
				t.Fatal(x)
			}
		case "http":
			if x.Request == nil || x.Lane != "e1" || x.DialUS < 0 || x.ReadyUS < x.DialUS || x.FirstUS < x.ReadyUS || x.OffsetUS < 0 {
				t.Fatal(x)
			}
			if x.HTTP == 302 {
				if x.End != "redirect" || x.Written != 0 {
					t.Fatal(x)
				}
			} else if x.HTTP != 200 || x.BodyUS < x.FirstUS || x.RX != 15 || x.Written != 15 {
				t.Fatal(x)
			}
		case "wire":
			if x.Lane != "e1" || x.DialUS < 0 || x.ReadyUS < x.DialUS || x.FirstUS < x.ReadyUS || x.CloseUS < x.ReadyUS || x.CloseUS > x.TotalUS || x.RX <= 15 || x.TX == 0 || x.Attempt != 1 {
				t.Fatal(x)
			}
		}
	}
	for _, x := range r.Rows {
		if (x.Kind == "wire" && ids[x.Parent] != "http") || (x.Kind == "http" && ids[x.Parent] != "file") {
			t.Fatal(x)
		}
	}
	if counts["file"] != 1 || counts["http"] != 2 || counts["wire"] != 2 {
		t.Fatal(counts)
	}
	if a.traces.current() != nil {
		t.Fatal("stop did not stop")
	}
	if raw, _ := json.Marshal(a.state()); bytes.Contains(raw, []byte(r.Session)) {
		t.Fatal("diagnostic data in snapshot")
	}
}

func TestTraceExpiryAndLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var store traceStore
		session := newTrace(nil)
		store.install(session)
		for i := range traceLimit + 3 {
			session.commit(nil, traceRow{Attempt: i})
		}
		r := session.report()
		if len(r.Rows) != traceLimit || r.Dropped != 3 || r.Rows[0].Attempt != 3 || r.Rows[len(r.Rows)-1].Attempt != traceLimit+2 {
			t.Fatal("wrong ring bounds")
		}
		time.Sleep(traceLifetime)
		synctest.Wait()
		if store.current() != nil || store.session.Load() != nil || len(session.report().Rows) != 0 {
			t.Fatal("expired session retained")
		}
	})
}

func TestTraceInFlight(t *testing.T) {
	s := newTrace(nil)
	x := s.begin("shared", "", "site.invalid")
	x.selected(exit{key: "other"})
	if got := s.report().Rows[0]; got.DialUS != -1 || got.FirstUS != -1 || got.End != "in-flight" {
		t.Fatal(got)
	}
	x.dial(time.Now(), nil)
	x.received(123)
	s.stop()
	frozen := s.report().Rows[0]
	if frozen.RX != 123 || frozen.FirstUS < 0 || frozen.End != "in-flight" || frozen.DialUS < 0 {
		t.Fatal(frozen)
	}
	x.received(456)
	x.release()
	if got := s.report().Rows; len(got) != 1 || got[0].RX != 123 || got[0].End != "in-flight" {
		t.Fatal(got)
	}
	s = newTrace(nil)
	x = s.begin("http", "", "")
	x.publish()
	x.finish("cancel")
	x.publish()
	if rows := s.report().Rows; len(rows) != 1 || rows[0].End != "cancel" {
		t.Fatal(rows)
	}
}

func TestTraceWireFailureAndClose(t *testing.T) {
	s := newTrace(nil)
	for _, reason := range []string{"no-reply", "timeout", "error"} {
		x := s.begin("wire", "parent", "example.invalid:443")
		var err error
		if reason == "timeout" {
			err = context.DeadlineExceeded
		}
		if reason == "error" {
			err = errors.New("user:pass@secret.invalid")
		}
		x.selected(exit{key: "private"})
		x.dial(time.Now(), err)
		if err == nil {
			c, p := net.Pipe()
			mc := &measuredConn{Conn: c, trace: x, lane: &metric{}, total: &meter{}}
			go func() { io.Copy(io.Discard, p); p.Close() }()
			if _, e := mc.Write([]byte("request")); e != nil {
				t.Fatal(e)
			}
			mc.Close()
			mc.Close()
		}
		rows := s.report().Rows
		row := rows[len(rows)-1]
		if row.End != reason || row.FirstUS != -1 || row.LastUS != -1 || row.RX != 0 || row.DialUS < 0 {
			t.Fatal(row)
		}
	}
	if len(s.report().Rows) != 3 {
		t.Fatal("duplicate close")
	}
}

func TestTraceExactJoin(t *testing.T) {
	rows := []traceRow{
		{ID: "a", Kind: "http", Path: "native"}, {ID: "b", Kind: "http", Path: "native"}, {ID: "c", Kind: "http", Lane: "unknown"},
		{ID: "a", Kind: "native", Path: "shared", Bridge: "one", Lane: "unknown"},
		{ID: "b", Kind: "native", Path: "wifi", Bridge: "two", Lane: "e1", Tries: []traceTry{{Path: "shared"}, {Path: "wifi", Lane: "e1"}}},
		{ID: "one", Kind: "shared", Lane: "e7"}, {ID: "two", Kind: "shared", Lane: "e6"},
		{ID: "d", Kind: "http", Path: "system-fallback", RX: 123, Written: 123},
		{ID: "d", Kind: "native", Path: "shared", Bridge: "lost", Lane: "unknown", Tries: []traceTry{{Path: "shared"}}},
		{ID: "lost", Kind: "shared", Lane: "e9"},
		{ID: "a", Kind: "http", Path: "client", Lane: "e8"},
	}
	linkExits(rows)
	if rows[0].Lane != "e7" || rows[1].Lane != "e1" || rows[2].Lane != "unknown" || rows[4].Tries[0].Lane != "e6" {
		t.Fatal(rows)
	}
	if rows[7].Lane != "unknown" || rows[7].TriedLane != "e9" || rows[8].Tries[0].Lane != "e9" || rows[10].Lane != "e8" {
		t.Fatal("attempt confused with payload route", rows)
	}
}

func TestTraceLanesAfterReconnect(t *testing.T) {
	v := snapshot{Devices: []device{{identity: identity{ID: "a"}}, {identity: identity{ID: "b"}}},
		Lanes: []laneView{{ID: "one", Owner: "a"}, {ID: "two", Owner: "a"}, {ID: "third", Owner: "b"}}}
	s := newTrace(v.Lanes)
	order := s.laneOrder(v)
	if order[0].Device != 1 || order[1].Device != 1 || order[2].Device != 2 || order[2].Alias != "e3" {
		t.Fatal(order)
	}
	v.Lanes = []laneView{{ID: "third", Owner: "b"}, {ID: "new", Owner: "missing"}}
	changed := s.laneOrder(v)
	if changed[0] != order[2] || changed[1].Device != 0 || changed[1].Alias != s.alias("new") || changed[1].Alias == "new" {
		t.Fatal(changed)
	}
}

func TestTraceLocalAuthorization(t *testing.T) {
	host := testApp(t, "host")
	ui, err := newUI(host)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.close()
	wrong := ui.access
	wrong.Key = strings.Repeat("0", 64)
	if _, e := wrong.call("trace-start", struct{}{}); e == nil {
		t.Fatal("missing authorization")
	}
	if _, e := ui.access.call("trace-start", struct{}{}); e != nil {
		t.Fatal(e)
	}
	if _, e := ui.access.call("system/trace", nil); e == nil {
		t.Fatal("unexpected system bridge")
	}
	if _, e := ui.access.call("trace", nil); e != nil {
		t.Fatal(e)
	}
	if _, e := ui.access.call("trace-stop", struct{}{}); e != nil {
		t.Fatal(e)
	}
}
