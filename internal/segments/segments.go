// Package segments downloads one HTTP representation into a temporary file.
package segments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Progress counts file bytes, excluding the probe. Total is -1 while the
// length is unknown. Connections is the number of workers for this transfer.
type Progress struct {
	Received, Total int64
	Connections     int
	Parallel        bool
}

// Request describes one attempt. Part is stable across suffix retries. End
// is exclusive, or -1 for a single GET of unknown length. No URL or tag.
type Request struct {
	Kind             string
	Part, Start, End int64
	Attempt          int
}

// Observer can install transport tracing on each request. Its completion
// callback receives the bytes actually written by this attempt (even when
// interrupted). Requests on different workers can overlap.
type Observer func(context.Context, Request) (context.Context, func(written int64, err error))

type observerKey struct{}
type writtenKey struct{}

func WithObserver(ctx context.Context, observer Observer) context.Context {
	return context.WithValue(ctx, observerKey{}, observer)
}

var (
	errFallback = errors.New("range download unavailable")
	errResponse = errors.New("invalid or inconsistent download response")
	errRequest  = errors.New("download request failed")
	errRead     = errors.New("incomplete download response")
	errFile     = errors.New("temporary file operation failed")
)

// FailureKind exposes only stable categories. Returning the original HTTP
// error to callers could disclose a signed URL. Keep retry sentinels private.
func FailureKind(err error) string {
	switch {
	case errors.Is(err, errFallback):
		return "range-fallback"
	case errors.Is(err, errResponse):
		return "invalid"
	case errors.Is(err, errRead):
		return "truncated"
	case errors.Is(err, errFile):
		return "file"
	case errors.Is(err, errRequest):
		return "request"
	}
	return ""
}

type download struct {
	client *http.Client
	url    string
	file   *os.File
	report func(Progress)

	mu       sync.Mutex
	progress Progress
	last     time.Time
}

// Fetch writes to an empty temporary file owned by the caller. The caller
// configures URL and redirect policy, timeouts and independent connections
// on client. Only publish the file on success. Reports run serially and end
// before Fetch returns.
func Fetch(ctx context.Context, client *http.Client, rawURL string, file *os.File, workers int, report func(Progress)) error {
	if client == nil || file == nil || workers < 1 || workers > 16 {
		return errors.New("invalid download parameters")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		return errFile
	}

	d := &download{client: client, url: rawURL, file: file, report: report}
	err := d.fetch(ctx, workers)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		// All writers have stopped. The caller still owns cleanup if this fails.
		_ = file.Truncate(0)
		return err
	}
	if report != nil {
		d.progress.Total = d.progress.Received
		report(d.progress)
	}
	return nil
}

func (d *download) begin(total int64, workers int) {
	d.progress = Progress{Total: total, Connections: workers, Parallel: workers > 1}
	if d.report != nil {
		d.last = time.Now()
		d.report(d.progress)
	}
}

func (d *download) added(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.progress.Received += int64(n)
	if d.report != nil && time.Since(d.last) >= 200*time.Millisecond {
		d.last = time.Now()
		d.report(d.progress)
	}
}

type source struct {
	total       int64
	tag, target string
}

type sourceKey struct{}

// MatchesProbe is true only for a conditional range of the exact URL and
// version accepted by probe. Redirects are rechecked before every dial.
func MatchesProbe(r *http.Request) bool {
	s, ok := r.Context().Value(sourceKey{}).(source)
	return ok && s.tag != "" && s.target != "" && r.Method == http.MethodGet &&
		r.Header.Get("Range") != "" && r.Header.Get("If-Range") == s.tag &&
		r.URL != nil && r.URL.String() == s.target
}

func (d *download) fetch(ctx context.Context, workers int) error {
	if workers > 1 {
		var src source
		err := retry(ctx, func(attempt int) error {
			return d.get(ctx, Request{"probe", -1, 0, 1, attempt}, "", func(ctx context.Context, r *http.Response) error {
				return d.probe(ctx, r, &src)
			})
		})
		if err == nil && src.total > 0 {
			// A release endpoint may sign a different redirect URL on every
			// request. Reuse the exact, already validated probe destination.
			// Each part still has to match its URL, range, size and validator.
			d.url = src.target
			return d.parallel(ctx, src, workers)
		}
		if err != errFallback {
			return err
		}
	}
	return retry(ctx, func(attempt int) error {
		return d.get(ctx, Request{"single", 0, 0, -1, attempt}, "", d.single)
	})
}

// A server ignoring Range already sent the complete representation. Consume
// that response directly. Only a validated partial response populates src.
func (d *download) probe(ctx context.Context, r *http.Response, src *source) error {
	switch r.StatusCode {
	case http.StatusOK:
		return d.single(ctx, r)
	case http.StatusRequestedRangeNotSatisfiable, http.StatusNotImplemented, http.StatusBadRequest:
		return errFallback
	case http.StatusPartialContent:
		// Validate the probe below before scheduling any other requests.
	default:
		return statusError(r)
	}
	total, ok := contentRange(r, 0, 0)
	if !ok {
		return errResponse
	}
	if total == 1 {
		d.begin(1, 1)
		_, err := d.copy(ctx, r.Body, 0, 1, make([]byte, 2))
		return err
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 2))
	if err != nil || len(b) == 0 {
		return errRequest
	}
	if len(b) != 1 {
		return errResponse
	}
	tag := validator(r.Header)
	if total < 0 || tag == "" || r.Request == nil || r.Request.URL == nil {
		return errFallback
	}
	*src = source{total, tag, r.Request.URL.String()}
	return nil
}

func (d *download) single(ctx context.Context, r *http.Response) error {
	if r.StatusCode != http.StatusOK {
		return statusError(r)
	}
	if len(r.Header.Values("Content-Range")) != 0 {
		return errResponse
	}
	d.begin(r.ContentLength, 1)
	_, err := d.copy(ctx, r.Body, 0, r.ContentLength, make([]byte, 64<<10))
	return err
}

func (d *download) parallel(ctx context.Context, src source, workers int) error {
	// Keep several chunks per worker for long transfers. Faster paths take
	// the next available chunk instead of waiting for a fixed stripe.
	chunk := 1 + (src.total-1)/int64(4*workers)
	chunk = min(max(chunk, 1<<20), 8<<20, 1+(src.total-1)/int64(workers))
	workers = int(min(int64(workers), 1+(src.total-1)/chunk))
	d.begin(src.total, workers)

	ctx, cancel := context.WithCancelCause(context.WithValue(ctx, sourceKey{}, src))
	defer cancel(nil)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var next int64
	for range workers {
		wg.Go(func() {
			buf := make([]byte, 64<<10)
			for ctx.Err() == nil {
				mu.Lock()
				start := next
				next += min(chunk, src.total-next)
				end := next
				mu.Unlock()
				if start == end {
					return
				}
				if err := d.part(ctx, src, start/chunk, start, end, buf); err != nil {
					cancel(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func (d *download) part(ctx context.Context, src source, part, start, end int64, buf []byte) error {
	return retry(ctx, func(attempt int) error {
		return d.get(ctx, Request{"part", part, start, end, attempt}, src.tag, func(ctx context.Context, r *http.Response) error {
			if r.StatusCode != http.StatusPartialContent {
				return statusError(r)
			}
			// The same entity-tag on a different resource is not a match.
			if r.Request == nil || r.Request.URL == nil || r.Request.URL.String() != src.target {
				return errResponse
			}
			total, ok := contentRange(r, start, end-1)
			if !ok || total != src.total || validator(r.Header) != src.tag {
				return errResponse
			}
			n, err := d.copy(ctx, r.Body, start, end-start, buf)
			start += n
			if err == errRead && start < end {
				// Retry only the missing suffix under the same If-Range.
				return errRequest
			}
			return err
		})
	})
}

func (d *download) copy(ctx context.Context, body io.Reader, offset, size int64, buf []byte) (int64, error) {
	var copied int64
	written, _ := ctx.Value(writtenKey{}).(*int64)
	for {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		n, err := body.Read(buf)
		if n > 0 {
			if size >= 0 && int64(n) > size-copied {
				return copied, errResponse
			}
			committed, writeErr := d.file.WriteAt(buf[:n], offset+copied)
			if written != nil {
				*written += int64(committed)
			}
			if writeErr != nil {
				return copied, errFile
			}
			copied += int64(n)
			d.added(n)
		}
		if err == io.EOF && (size < 0 || copied == size) {
			return copied, nil
		}
		if err != nil {
			return copied, errRead
		}
	}
}

// Only transient failures before a full response are eligible for retry.
func retry(ctx context.Context, run func(int) error) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := run(attempt + 1)
		if err != errRequest || attempt == 2 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After((100 * time.Millisecond) << attempt):
		}
	}
}

func (d *download) get(ctx context.Context, info Request, tag string, consume func(context.Context, *http.Response) error) (err error) {
	if observe, _ := ctx.Value(observerKey{}).(Observer); observe != nil {
		var written int64
		var done func(int64, error)
		ctx, done = observe(ctx, info)
		if done != nil {
			ctx = context.WithValue(ctx, writtenKey{}, &written)
			defer func() { done(written, err) }()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return errors.New("invalid download address")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if info.End >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", info.Start, info.End-1))
	}
	if tag != "" {
		req.Header.Set("If-Range", tag)
	}
	r, err := d.client.Do(req)
	if err != nil {
		// net/http errors can contain the URL or redirect policy details.
		if r != nil {
			return errors.New("download redirect rejected")
		}
		return errRequest
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case http.StatusRequestTimeout, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return errRequest
	case http.StatusOK, http.StatusPartialContent:
		enc := r.Header.Values("Content-Encoding")
		if r.Uncompressed || (len(enc) > 0 && (len(enc) != 1 || !strings.EqualFold(enc[0], "identity"))) ||
			strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/byteranges") {
			return errResponse
		}
	}
	return consume(ctx, r)
}

func statusError(r *http.Response) error {
	return fmt.Errorf("unexpected download status %d", r.StatusCode)
}

// An entity-tag is a single quoted opaque value, with no backslash escaping.
// RFC 9110 sections 8.8.2.2 and 13.1.5 allow an HTTP date only in
// the absence of an entity tag. Leave a minute for clock skew. Require
// an exact match on every response, including retries on another exit.
func validator(h http.Header) string {
	if len(h.Values("ETag")) > 0 {
		return strongTag(h)
	}
	if len(h.Values("Last-Modified")) != 1 || len(h.Values("Date")) != 1 {
		return ""
	}
	modified, err := http.ParseTime(h.Get("Last-Modified"))
	if err != nil {
		return ""
	}
	at, err := http.ParseTime(h.Get("Date"))
	if err != nil || at.Sub(modified) < time.Minute || at.After(time.Now().Add(5*time.Minute)) {
		return ""
	}
	return modified.UTC().Format(http.TimeFormat)
}

func strongTag(h http.Header) string {
	tags := h.Values("ETag")
	if len(tags) != 1 {
		return ""
	}
	s := tags[0]
	if len(s) < 3 || s[0] != '"' || s[len(s)-1] != '"' {
		return ""
	}
	for i := 1; i < len(s)-1; i++ {
		if s[i] < 0x21 || s[i] == '"' || s[i] == 0x7f {
			return ""
		}
	}
	return s
}

// contentRange validates the exact inclusive interval and returns -1 for
// unknown lengths. Numeric fields are decimal digits with no sign or suffix.
func contentRange(r *http.Response, start, last int64) (int64, bool) {
	values := r.Header.Values("Content-Range")
	if len(values) != 1 || (r.ContentLength >= 0 && r.ContentLength != last-start+1) {
		return 0, false
	}
	unit, span, _ := strings.Cut(values[0], " ")
	bounds, size, _ := strings.Cut(span, "/")
	left, right, _ := strings.Cut(bounds, "-")
	first, err1 := strconv.ParseUint(left, 10, 63)
	end, err2 := strconv.ParseUint(right, 10, 63)
	if !strings.EqualFold(unit, "bytes") || err1 != nil || err2 != nil || int64(first) != start || int64(end) != last {
		return 0, false
	}
	if size == "*" {
		return -1, true
	}
	total, err := strconv.ParseUint(size, 10, 63)
	return int64(total), err == nil && int64(total) > last
}
