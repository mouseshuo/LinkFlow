package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/segments"
)

type attemptKey struct{}
type traceAttempt struct {
	job  *traceSpan
	info segments.Request
	hop  *traceHTTP
}

func (job *traceSpan) observe(ctx context.Context, info segments.Request) (context.Context, func(int64, error)) {
	a := &traceAttempt{job: job, info: info}
	return context.WithValue(ctx, attemptKey{}, a), func(n int64, err error) {
		if h := a.hop; h != nil {
			h.mu.Lock()
			h.row.Written = n
			h.finish(traceEnd(err))
			h.mu.Unlock()
		}
	}
}

type traceTransport struct{ http.RoundTripper }
type traceHTTP struct {
	*traceSpan
	// A canceled RoundTrip may return before DialContext and trace
	// callbacks finish. Snapshot the request without waiting on the dial.
	mu sync.Mutex
}

func (t traceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	a, _ := r.Context().Value(attemptKey{}).(*traceAttempt)
	if a == nil {
		return t.RoundTripper.RoundTrip(r)
	}
	if prev := a.hop; prev != nil {
		prev.mu.Lock()
		prev.finish("redirect")
		prev.mu.Unlock()
		a.hop = nil
	}
	x := a.job.s.begin("http", a.job.row.ID, r.URL.Host)
	if x == nil {
		return t.RoundTripper.RoundTrip(r)
	}
	x.row.Request = &a.info
	x.row.OffsetUS = x.start.Sub(a.job.start).Microseconds()
	x.row.Attempt = a.info.Attempt
	x.publish()
	h := &traceHTTP{traceSpan: x}
	a.hop = h
	ctx := context.WithValue(r.Context(), traceKey{}, h)
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			h.mu.Lock()
			h.row.Lane = h.s.alias(assignedLane(info.Conn))
			h.publish()
			h.mu.Unlock()
		},
		GotFirstResponseByte: func() {
			h.mu.Lock()
			h.row.FirstUS = h.us()
			h.publish()
			h.mu.Unlock()
		},
	}
	resp, err := t.RoundTripper.RoundTrip(r.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err == nil {
		h.mu.Lock()
		h.row.HTTP = resp.StatusCode
		h.publish()
		h.mu.Unlock()
		resp.Body = &traceBody{resp.Body, x}
	}
	return resp, err
}

type traceBody struct {
	io.ReadCloser
	x *traceSpan
}

func (b *traceBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.x.received(n)
	return n, err
}

func (a *controller) fileDial(ctx context.Context, addr string) (net.Conn, error) {
	h, _ := ctx.Value(traceKey{}).(*traceHTTP)
	if h == nil {
		return a.open(ctx, addr)
	}
	start := time.Now()
	path := "client"
	defer func() {
		h.mu.Lock()
		h.row.DialUS = time.Since(start).Microseconds()
		h.row.Path = path
		h.publish()
		h.mu.Unlock()
	}()
	// For a host file only, explicitly request an attributed stream over
	// the pinned local channel. Never replay after delivering a socket.
	// Old hosts, system members and non-file traffic keep their usual path.
	if d := a.traceHost; d != nil && h.s.native && a.traces.current() == h.s && systemReady(a.state(), true) {
		if c, err := d.openPoolStream(ctx, addr, h.traceSpan); err == nil {
			path = "native"
			return c, nil
		}
		path = "system-fallback"
	}
	return a.open(ctx, addr)
}
