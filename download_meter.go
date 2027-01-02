package main

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// The data stream carries just the ID of its chosen lane. A member already
// knows these IDs from the dashboard. No HTTP request or path is sent to it.
type assignedConn struct {
	net.Conn
	laneID  string
	address addressInfo
}

func (c *assignedConn) CloseWrite() error { return closeWrite(c.Conn) }
func assignedLane(conn net.Conn) string {
	for {
		switch c := conn.(type) {
		case *authorizedConn:
			conn = c.Conn
		case *forwardMeter:
			conn = c.Conn
		case *tls.Conn:
			conn = c.NetConn()
		case *measuredConn:
			return c.laneID
		case *assignedConn:
			return c.laneID
		default:
			return ""
		}
	}
}

type contribution struct {
	Name       string
	Bytes      int64
	VerifiedIP bool `json:",omitempty"`
}
type transferCounter struct {
	atomic.Int64
	reused atomic.Bool
}
type transferTotals struct {
	sync.Mutex
	names      map[string]string
	received   map[string]*transferCounter
	site       *verifiedSite
	system     bool
	sharedDone bool
}

func newTransferTotals(lanes []laneView) *transferTotals {
	t := &transferTotals{names: map[string]string{}, received: map[string]*transferCounter{}}
	for _, l := range lanes {
		t.names[l.ID] = l.Name
	}
	return t
}

// The Windows system channel only contains original exits. Add member
// traffic over the same interval, including streams opened before this job.
func (t *transferTotals) addShared(id, name string, n int64) {
	t.Lock()
	defer t.Unlock()
	if t.sharedDone {
		return
	}
	key := "shared-" + id
	if t.received[key] == nil {
		t.received[key] = &transferCounter{}
		t.names[key] = name
	}
	t.received[key].Add(n)
}
func (t *transferTotals) counter(key string) *transferCounter {
	t.Lock()
	defer t.Unlock()
	if v := t.received[key]; v != nil {
		return v
	}
	v := &transferCounter{}
	t.received[key] = v
	return v
}
func (t *transferTotals) snapshot() []contribution {
	t.Lock()
	defer t.Unlock()
	out := []contribution{}
	for key, v := range t.received {
		n := v.Load()
		if n <= 0 {
			continue
		}
		label := t.names[key]
		if key == "system" && label == "" {
			label = "主机多路出口"
		}
		if label == "" {
			label = "其他出口"
		}
		if key == "" {
			label = "本机直连"
		}
		out = append(out, contribution{Name: label, Bytes: n, VerifiedIP: v.reused.Load()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes == out[j].Bytes {
			return out[i].Name < out[j].Name
		}
		return out[i].Bytes > out[j].Bytes
	})
	return out
}

type trackedBody struct {
	io.ReadCloser
	received *transferCounter
	reused   bool
}

func (b *trackedBody) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf)
	if n > 0 {
		if b.reused {
			b.received.reused.Store(true)
		}
		b.received.Add(int64(n))
	}
	return n, err
}

type trackedTransport struct {
	http.RoundTripper
	totals *transferTotals
}

func (t trackedTransport) CloseIdleConnections() {
	if h, ok := t.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		h.CloseIdleConnections()
	}
}
func (t trackedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var lane atomic.Pointer[transferCounter]
	var socket atomic.Pointer[addressInfo]
	ctx := r.Context()
	p := t.totals.site.plan(r, time.Now())
	if p.dest != "" {
		ctx = context.WithValue(ctx, ipPlanKey{}, p)
	}
	trace := httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		if p.dest != "" {
			addr := fileAddress(info.Conn)
			socket.Store(&addr)
		}
		lane.Store(t.totals.counter(assignedLane(info.Conn)))
	}}
	res, err := t.RoundTripper.RoundTrip(r.WithContext(httptrace.WithClientTrace(ctx, &trace)))
	if err != nil {
		t.totals.site.fail(p)
		return res, err
	}
	info := socket.Load()
	if info != nil {
		t.totals.site.observe(p, res, *info, time.Now())
	}
	probe := res.StatusCode == http.StatusPartialContent && r.Header.Get("Range") == "bytes=0-0" && res.Header.Get("Content-Range") != "bytes 0-0/1"
	if n := lane.Load(); n != nil && !probe && (res.StatusCode == http.StatusOK || res.StatusCode == http.StatusPartialContent) {
		res.Body = &trackedBody{res.Body, n, info != nil && info.reused}
	}
	return res, nil
}

// An optional system-wide routing integration can report aggregate counters.
// These are always labeled separately from measured per-file response bytes.
var systemTransferMeter func(context.Context, *transferTotals) func()
