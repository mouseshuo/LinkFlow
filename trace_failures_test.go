package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/segments"
)

type brokenTraceBody struct{ err error }

func (b brokenTraceBody) Read(p []byte) (int, error) { return copy(p, "abc"), b.err }
func (b brokenTraceBody) Close() error               { return nil }

func TestTraceHTTPFailures(t *testing.T) {
	for _, test := range []struct {
		cause   string
		status  int
		bodyErr error
	}{
		{"timeout", 0, context.DeadlineExceeded},
		{"truncated", 200, io.ErrUnexpectedEOF},
		{"reset", 200, syscall.ECONNRESET},
		{"status", 404, nil},
		{"invalid", 200, nil},
	} {
		t.Run(test.cause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				file, err := os.CreateTemp(t.TempDir(), "part")
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				session := newTrace(nil)
				job := session.begin("file", "", "")
				ctx := segments.WithObserver(t.Context(), job.observe)
				client := &http.Client{Transport: traceTransport{downloadTransport(func(r *http.Request) (*http.Response, error) {
					if test.status == 0 {
						return nil, fmt.Errorf("secret: %w", test.bodyErr)
					}
					res := &http.Response{StatusCode: test.status, Header: make(http.Header), Body: brokenTraceBody{test.bodyErr}, ContentLength: 12, Request: r}
					if test.cause == "invalid" {
						res.Header.Set("Content-Encoding", "gzip")
					}
					return res, nil
				})}}
				if err := segments.Fetch(ctx, client, "http://example.invalid/?secret", file, 1, nil); err == nil {
					t.Fatal("failure reported as successful")
				}
				rows := session.report().Rows
				if len(rows) == 0 {
					t.Fatal("lost failed attempt")
				}
				for _, r := range rows {
					if r.Cause != test.cause || r.End == "ok" || r.Cause == "timeout" && r.End != "timeout" {
						t.Fatal(r)
					}
					if test.status == 200 && test.bodyErr != nil && (r.RX != 3 || r.Written != 3) {
						t.Fatal("lost partial data", r)
					}
				}
				raw, _ := json.Marshal(rows)
				if bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("example.invalid")) {
					t.Fatal("raw error leaked")
				}
			})
		})
	}
}

func TestTraceSiblingCancel(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "part")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := newTrace(nil)
	job := s.begin("file", "", "")
	ctx := segments.WithObserver(t.Context(), job.observe)
	started := make(chan struct{})
	client := &http.Client{Transport: traceTransport{downloadTransport(func(r *http.Request) (*http.Response, error) {
		res := &http.Response{Request: r, Header: make(http.Header), StatusCode: 206, ContentLength: 1, Body: io.NopCloser(strings.NewReader("x"))}
		switch r.Header.Get("Range") {
		case "bytes=0-0":
			res.Header.Set("Content-Range", "bytes 0-0/16")
			res.Header.Set("ETag", `"test"`)
		case "bytes=0-7":
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				return nil, context.DeadlineExceeded
			}
			res.StatusCode = 403
		case "bytes=8-15":
			close(started)
			<-r.Context().Done()
			return nil, context.Cause(r.Context())
		default:
			return nil, errors.New("unexpected range")
		}
		return res, nil
	})}}
	if err := segments.Fetch(ctx, client, "http://example.invalid/a", f, 2, nil); err == nil {
		t.Fatal("rejection ignored")
	}
	seen := map[int64]string{}
	for _, r := range s.report().Rows {
		seen[r.Request.Part] = r.Cause
	}
	if len(seen) != 3 || seen[-1] != "" || seen[0] != "status" || seen[1] != "sibling-cancel" {
		t.Fatal(seen)
	}
}

func TestTraceJobCancelCause(t *testing.T) {
	for _, want := range []string{"user-cancel", "route-change", "stall"} {
		t.Run(want, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := testApp(t, "Group")
				s := newTrace(nil)
				a.traces.install(s)
				defer s.timer.Stop()
				entered := make(chan struct{})
				client := &http.Client{Transport: downloadTransport(func(r *http.Request) (*http.Response, error) {
					close(entered)
					<-r.Context().Done()
					return nil, r.Context().Err()
				})}
				if err := a.startFile(downloadRequest{Name: "part.bin", Workers: 1}, "http://example.invalid", t.TempDir(), client); err != nil {
					t.Fatal(err)
				}
				<-entered
				start := time.Now()
				switch want {
				case "user-cancel":
					a.download.cancelJob()
				case "route-change":
					a.detachFlowsLocked()
				}
				<-a.download.done
				if want == "stall" && time.Since(start) != 100*time.Second {
					t.Fatal("unexpected guard time", time.Since(start))
				}
				rows := s.report().Rows
				if len(rows) != 2 {
					t.Fatal(rows)
				}
				for _, r := range rows {
					if r.End != "cancel" || r.Cause != want {
						t.Fatal(r)
					}
				}
			})
		})
	}
}

func TestTraceRangeIgnored(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "part")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := newTrace(nil)
	ctx := segments.WithObserver(t.Context(), s.begin("file", "", "").observe)
	client := &http.Client{Transport: traceTransport{downloadTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{Request: r, Header: make(http.Header), StatusCode: 200, ContentLength: 4, Body: io.NopCloser(strings.NewReader("data"))}, nil
	})}}
	if err := segments.Fetch(ctx, client, "http://example.invalid", f, 4, nil); err != nil {
		t.Fatal(err)
	}
	rows := s.report().Rows
	if len(rows) != 1 || !rows[0].FullBody || rows[0].Request.Kind != "probe" || rows[0].Written != 4 || rows[0].Request.End != 1 {
		t.Fatal(rows)
	}
}

func TestTraceRenewOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &groupPool{}
		var calls atomic.Int32
		renew := func() { calls.Add(1); time.Sleep(2500 * time.Millisecond) }
		start := time.Now()
		out := make(chan error, 16)
		for i := range 16 {
			go func() {
				budget := 9500 * time.Millisecond
				if i == 0 {
					budget = 200 * time.Millisecond
				}
				ctx, cancel := context.WithTimeout(t.Context(), budget)
				defer cancel()
				out <- p.ensureReady(ctx, false, renew)
			}()
		}
		if err := <-out; !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 200*time.Millisecond {
			t.Fatal("late cancellation", err)
		}
		for range 15 {
			if err := <-out; err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("unconfirmed renewal", err)
			}
		}
		if calls.Load() != 1 || time.Since(start) != 2500*time.Millisecond {
			t.Fatal(calls.Load(), time.Since(start))
		}
	})
}
