package segments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const etag = `"version-1"`

func setup(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *os.File) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("expected identity GET")
		}
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	s.Client().Transport.(*http.Transport).DisableKeepAlives = true
	s.Client().Timeout = 5 * time.Second
	f, err := os.CreateTemp(t.TempDir(), "download-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return s, f
}

func checkFile(t *testing.T, f *os.File, want []byte) {
	t.Helper()
	got, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("wrong bytes, got length %d, want %d", len(got), len(want))
	}
}

// Return the requested half-open interval and set the corresponding headers.
func interval(t *testing.T, w http.ResponseWriter, r *http.Request, size int) (int, int) {
	t.Helper()
	span := r.Header.Get("Range")
	tag := r.Header.Get("If-Range")
	var start, last int
	n, err := fmt.Sscanf(span, "bytes=%d-%d", &start, &last)
	if err != nil || n != 2 || start < 0 || last < start || last >= size || (tag != etag && !(span == "bytes=0-0" && tag == "")) {
		t.Errorf("unexpected request %q, If-Range %q", span, tag)
		return 0, 1
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, last, size))
	w.Header().Set("ETag", etag)
	return start, last + 1
}

func TestParallel(t *testing.T) {
	data := make([]byte, (7<<20)+37)
	for i := range data {
		data[i] = byte((i * 13) ^ (i >> 17))
	}
	var active, parts, probes atomic.Int32
	ready := make(chan struct{})
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		start, end := interval(t, w, r, len(data))
		if r.Header.Get("If-Range") == "" {
			probes.Add(1)
		} else {
			if active.Add(1) > 3 {
				t.Error("exceeded worker limit")
			}
			defer active.Add(-1)
			// Hold the first two requests until a third worker takes a
			// second chunk. Fixed stripes cannot pass this barrier.
			switch parts.Add(1) {
			case 1, 2:
				select {
				case <-ready:
				case <-r.Context().Done():
					return
				}
			case 4:
				close(ready)
			}
		}
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start:end])
	})
	var reports []Progress
	start := time.Now()
	err := Fetch(t.Context(), s.Client(), s.URL, f, 3, func(p Progress) { reports = append(reports, p) })
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, f, data)
	if probes.Load() != 1 || parts.Load() < 4 {
		t.Fatal("expected one probe and dynamic work distribution")
	}
	total := int64(len(data))
	if len(reports) < 2 || len(reports) > 2+int(time.Since(start)/(200*time.Millisecond)) || reports[0].Received != 0 || reports[len(reports)-1].Received != total {
		t.Fatalf("unexpected progress %v", reports)
	}
	var prev int64
	for _, p := range reports {
		if !p.Parallel || p.Connections != 3 || p.Total != total || p.Received < prev || p.Received > total {
			t.Fatalf("invalid progress %+v", p)
		}
		prev = p.Received
	}
}

func TestSingle(t *testing.T) {
	for _, tc := range []struct {
		name     string
		workers  int
		tag      string
		data     string
		requests int32
	}{
		{"one worker", 1, "", "plain", 1},
		{"ignored range", 4, "", "all at once", 1},
		{"chunked", 4, "", "unknown size", 1},
		{"empty", 4, "", "", 2},
		{"one byte", 4, "", "x", 1},
		{"no tag", 4, "", "no tag", 2},
		{"weak tag", 4, `W/"tag"`, "weak tag", 2},
		{"invalid tag", 4, `"a", "b"`, "bad tag", 2},
		{"duplicate tag", 4, etag, "two tags", 2},
		{"unknown total", 4, etag, "unbounded", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				probe := count.Add(1) == 1 && tc.workers > 1
				if r.Header.Get("If-Range") != "" || (probe && r.Header.Get("Range") != "bytes=0-0") || (!probe && r.Header.Get("Range") != "") {
					t.Error("unexpected range request")
				}
				if probe {
					switch tc.name {
					case "ignored range":
					case "chunked":
						w.(http.Flusher).Flush()
					case "empty":
						w.Header().Set("Content-Range", "bytes */0")
						w.WriteHeader(416)
						return
					default:
						total := strconv.Itoa(len(tc.data))
						if tc.name == "unknown total" {
							total = "*"
						}
						w.Header().Set("Content-Range", "bytes 0-0/"+total)
						if tc.tag != "" {
							w.Header().Set("ETag", tc.tag)
						}
						if tc.name == "duplicate tag" {
							w.Header().Add("ETag", etag)
						}
						w.WriteHeader(206)
						w.Write([]byte(tc.data[:1]))
						return
					}
				}
				w.Write([]byte(tc.data))
			})
			var final Progress
			if err := Fetch(t.Context(), s.Client(), s.URL, f, tc.workers, func(p Progress) { final = p }); err != nil {
				t.Fatal(err)
			}
			checkFile(t, f, []byte(tc.data))
			size := int64(len(tc.data))
			if count.Load() != tc.requests || final != (Progress{Received: size, Total: size, Connections: 1}) {
				t.Fatalf("requests %d, progress %+v", count.Load(), final)
			}
		})
	}
}

func TestRejectInconsistent(t *testing.T) {
	for _, name := range []string{"changed tag", "lost tag", "wrong interval", "wrong total", "duplicate range", "wrong length", "extra bytes", "encoded", "ignored If-Range", "forbidden", "redirect", "invalid probe", "bad single", "short single"} {
		t.Run(name, func(t *testing.T) {
			data := []byte("abcdefgh")
			s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				if name == "short single" {
					w.Header().Set("Content-Length", "20")
					w.Write(data)
					return
				}
				if name == "bad single" {
					w.Header().Set("Content-Range", "bytes 0-3/8")
					w.Write(data[:4])
					return
				}
				start, end := interval(t, w, r, len(data))
				if r.Header.Get("If-Range") == "" {
					if name == "invalid probe" {
						w.Header().Set("Content-Range", "bytes 0-0/8junk")
					}
				} else if start == 0 {
					switch name {
					case "changed tag":
						w.Header().Set("ETag", `"changed"`)
					case "lost tag":
						w.Header().Del("ETag")
					case "wrong interval":
						w.Header().Set("Content-Range", "bytes 1-4/8")
					case "wrong total":
						w.Header().Set("Content-Range", "bytes 0-3/9")
					case "duplicate range":
						w.Header().Add("Content-Range", "bytes 0-3/8")
					case "wrong length":
						w.Header().Set("Content-Length", "5")
					case "extra bytes":
						w.WriteHeader(206)
						w.(http.Flusher).Flush()
						w.Write(data)
						return
					case "encoded":
						w.Header().Set("Content-Encoding", "gzip")
					case "ignored If-Range":
						w.Write(data)
						return
					case "forbidden":
						http.Error(w, "secret", 403)
						return
					case "redirect":
						if r.URL.Path != "/other" {
							http.Redirect(w, r, "/other", 302)
							return
						}
					}
				}
				w.WriteHeader(206)
				w.Write(data[start:end])
			})
			err := Fetch(t.Context(), s.Client(), s.URL+"/secret?token=secret", f, 2, nil)
			if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), s.URL) {
				t.Fatalf("unexpected error %v", err)
			}
			checkFile(t, f, nil)
		})
	}
}

func TestRetrySuffix(t *testing.T) {
	for _, mode := range []string{"resume", "persistent", "changed"} {
		t.Run(mode, func(t *testing.T) {
			data := []byte("abcdefghijklmnop")
			var attempts atomic.Int32
			s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
				start, end := interval(t, w, r, len(data))
				if end == 8 {
					attempt := attempts.Add(1)
					if attempt > 1 && start != 3 {
						t.Errorf("expected suffix starting at 3, got %d", start)
					}
					if attempt == 1 || mode == "persistent" {
						w.Header().Set("Content-Length", strconv.Itoa(end-start))
						end = 3
					} else if mode == "changed" {
						w.Header().Set("ETag", `"new"`)
					}
				}
				w.WriteHeader(206)
				w.Write(data[start:end])
			})
			var last Progress
			err := Fetch(t.Context(), s.Client(), s.URL, f, 2, func(p Progress) { last = p })
			wantAttempts := int32(2)
			if mode == "persistent" {
				wantAttempts = 3
			}
			if attempts.Load() != wantAttempts {
				t.Fatalf("attempts %d", attempts.Load())
			}
			if mode == "resume" {
				if err != nil || last.Received != int64(len(data)) {
					t.Fatalf("err %v progress %+v", err, last)
				}
				checkFile(t, f, data)
			} else {
				if err == nil {
					t.Fatal("accepted incomplete or changed data")
				}
				checkFile(t, f, nil)
			}
		})
	}
}

func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	var started atomic.Int32
	stopped := make(chan struct{}, 2)
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		interval(t, w, r, 20)
		w.WriteHeader(206)
		w.Write([]byte("x"))
		if r.Header.Get("If-Range") == "" {
			return
		}
		w.(http.Flusher).Flush()
		if started.Add(1) == 2 {
			cancel(errors.New("secret"))
		}
		<-r.Context().Done()
		stopped <- struct{}{}
	})
	if err := Fetch(ctx, s.Client(), s.URL, f, 2, nil); err != context.Canceled {
		t.Fatalf("unexpected cancellation %v", err)
	}
	checkFile(t, f, nil)
	for range 2 {
		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Fatal("worker still connected")
		}
	}
}

func TestNoErrorLeak(t *testing.T) {
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/secret", 302) })
	s.Client().CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("secret") }
	for _, url := range []string{s.URL + "/secret", "://secret%xy"} {
		err := Fetch(t.Context(), s.Client(), url, f, 2, nil)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), s.URL) {
			t.Fatalf("unexpected error %v", err)
		}
	}
}

func TestWorkerLimitsAndTransientStatus(t *testing.T) {
	var requests atomic.Int32
	data := []byte("0123456789ABCDEF")
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		start, end := interval(t, w, r, len(data))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start:end])
	})
	for _, workers := range []int{0, 17} {
		if err := Fetch(t.Context(), s.Client(), s.URL, f, workers, nil); err == nil {
			t.Fatalf("accepted %d workers", workers)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("sent request with invalid workers")
	}
	if err := Fetch(t.Context(), s.Client(), s.URL, f, 16, nil); err != nil {
		t.Fatal(err)
	}
	checkFile(t, f, data)
	if requests.Load() != 18 {
		t.Fatalf("requests %d", requests.Load())
	}
}

func TestFailureCancelsSibling(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		start, _ := interval(t, w, r, 20)
		if r.Header.Get("If-Range") == "" {
			w.WriteHeader(206)
			w.Write([]byte("x"))
			return
		}
		if start == 0 {
			select {
			case <-started:
				w.WriteHeader(403)
			case <-r.Context().Done():
			}
			return
		}
		w.WriteHeader(206)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(stopped)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := Fetch(ctx, s.Client(), s.URL, f, 2, nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("unexpected error %v", err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("sibling still connected")
	}
	checkFile(t, f, nil)
}

func TestSignedRedirectIsResolvedOnce(t *testing.T) {
	data := []byte("released file")
	var redirects atomic.Int32
	s, f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release" {
			http.Redirect(w, r, fmt.Sprintf("/file?temporary=%d", redirects.Add(1)), http.StatusFound)
			return
		}
		if r.URL.RequestURI() != "/file?temporary=1" {
			t.Error("signed address changed")
		}
		start, end := interval(t, w, r, len(data))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[start:end])
	})
	if err := Fetch(t.Context(), s.Client(), s.URL+"/release", f, 4, nil); err != nil {
		t.Fatal(err)
	}
	if redirects.Load() != 1 {
		t.Fatal("requested a different signed link for a part")
	}
	checkFile(t, f, data)
}
