package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"syscall"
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
			end := traceEnd(err)
			if err != nil {
				if h.row.Cause == "" {
					h.row.Cause = transferCause(ctx, err)
					switch {
					case h.row.Cause == "range-fallback":
					case h.row.HTTP != 0 && h.row.HTTP != http.StatusOK && h.row.HTTP != http.StatusPartialContent:
						h.row.Cause = "status"
					case h.row.Cause == "request" && h.row.HTTP == http.StatusPartialContent && h.rx.Load() < info.End-info.Start:
						h.row.Cause = "truncated"
					}
				}
				switch h.row.Cause {
				case "stall", "user-cancel", "sibling-cancel", "route-change", "cancel":
					end = "cancel"
				case "timeout":
					end = "timeout"
				}
			}
			h.finish(end)
			h.mu.Unlock()
		}
	}
}

// The segment worker returns sanitized retry sentinels, so classify transport
// errors while they are still available. Never save error strings.
func transferCause(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		switch cause := context.Cause(ctx); {
		case errors.Is(cause, errUserCancel):
			return "user-cancel"
		case errors.Is(cause, errRouteChanged):
			return "route-change"
		case errors.Is(cause, errTransferStall):
			return "stall"
		case errors.Is(cause, context.DeadlineExceeded):
			return "timeout"
		case errors.Is(cause, context.Canceled):
			return "cancel"
		default:
			// Only the parallel segment coordinator cancels this context
			// with another request's failure.
			return "sibling-cancel"
		}
	}
	if code := segments.FailureKind(err); code != "" {
		return code
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "truncated"
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return "reset"
	}
	return traceEnd(err)
}

func (h *traceHTTP) failed(ctx context.Context, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.row.Cause == "" {
		h.row.Cause = transferCause(ctx, err)
		h.publish()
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
			h.row.ReadyUS = h.us()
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
	if err != nil {
		h.failed(r.Context(), err)
	} else {
		h.mu.Lock()
		h.row.HTTP = resp.StatusCode
		h.row.FullBody = a.info.Kind == "probe" && resp.StatusCode == http.StatusOK
		h.publish()
		h.mu.Unlock()
		resp.Body = &traceBody{resp.Body, h, r.Context()}
	}
	return resp, err
}

type traceBody struct {
	io.ReadCloser
	h   *traceHTTP
	ctx context.Context
}

func (b *traceBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.h.received(n)
	if err != nil && err != io.EOF {
		b.h.failed(b.ctx, err)
	}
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
