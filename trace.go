package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/maphash"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/segments"
)

// Diagnostics belong to the local console. None of these types are embedded
// in a peer snapshot, the event log, or a browser extension receipt.
const traceLimit = 1024
const traceLifetime = 15 * time.Minute

type traceStore struct {
	control sync.Mutex
	session atomic.Pointer[traceSession]
}

type traceSession struct {
	id          string
	expires     time.Time
	stopped     atomic.Bool
	native      bool // immutable after install, used on the download path
	nativeLanes int
	// Read and written only under traceStore.control.
	nativeState, nativeError string
	seed                     maphash.Seed
	lanes                    map[string]string
	mu                       sync.Mutex
	rows                     []traceRow
	live                     map[*traceSpan]traceRow
	timer                    *time.Timer
	dropped                  int
	untracked                int
}

type traceRow struct {
	Kind, ID                                    string
	Parent                                      string `json:",omitempty"`
	Bridge                                      string `json:",omitempty"`
	Site                                        string `json:",omitempty"`
	Lane, Path, Reason, End                     string
	TriedLane                                   string `json:",omitempty"`
	Cause                                       string `json:",omitempty"`
	NoReply, FullBody                           bool   `json:",omitempty"`
	StartedMS, DialUS, FirstUS, LastUS, TotalUS int64
	ReadyUS, CloseUS                            int64
	OffsetUS                                    int64 `json:",omitempty"`
	RX, TX                                      int64
	Attempt                                     int
	// Only HTTP records have a request, HTTP status and body timings.
	Request         *segments.Request `json:",omitempty"`
	HTTP            int               `json:",omitempty"`
	BodyUS, Written int64
	// The native scheduler may have tried multiple routes before success.
	Tries []traceTry `json:",omitempty"`
	Pool  *tracePool `json:",omitempty"`
}

type tracePool struct{ Native, Shared, Slot int }

type traceTry struct {
	Lane, Path, Reason, End string
	DialUS                  int64
}

type traceReport struct {
	Session        string
	Active, Native bool
	NativeState    string
	NativeError    string `json:",omitempty"`
	NativeLanes    int    `json:",omitempty"`
	SessionMissing bool   `json:",omitempty"`
	ExpiresMS      int64
	Dropped        int
	LaneOrder      []traceLane
	Rows           []traceRow
}

// LaneOrder follows the current local dashboard. Alias is stable within
// this capture, including if the dashboard order changes. Device numbers
// are one-based. Zero means the owner is absent from this snapshot.
type traceLane struct {
	Alias  string
	Device int
}

func (s *traceSession) laneOrder(v snapshot) []traceLane {
	positions := make(map[string]int, len(v.Devices))
	for i, d := range v.Devices {
		if d.ID != "" {
			positions[d.ID] = i + 1
		}
	}
	out := make([]traceLane, 0, len(v.Lanes))
	for _, l := range v.Lanes {
		out = append(out, traceLane{Alias: s.alias(l.ID), Device: positions[l.Owner]})
	}
	return out
}

func traceID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// The authenticated callback already has a unique, random first challenge.
// Its digest correlates both ends without changing the 3.4.2 handshake or
// logging a nonce, proof, lease key, address or source port.
func bridgeID(nonce []byte) string {
	d := sha256.Sum256(nonce)
	return hex.EncodeToString(d[:16])
}

func newTrace(lanes []laneView) *traceSession {
	s := &traceSession{id: traceID(), expires: time.Now().Add(traceLifetime), seed: maphash.MakeSeed(), lanes: map[string]string{}}
	for i, l := range lanes {
		s.lanes[l.ID] = "e" + strconv.Itoa(i+1)
	}
	s.live = make(map[*traceSpan]traceRow)
	return s
}

func (t *traceStore) current() *traceSession {
	if t == nil {
		return nil
	}
	s := t.session.Load()
	if s == nil || s.stopped.Load() || !time.Now().Before(s.expires) {
		return nil
	}
	return s
}

func (t *traceStore) install(s *traceSession) {
	if prev := t.session.Swap(s); prev != nil {
		prev.timer.Stop()
		prev.clear()
	}
	s.timer = time.AfterFunc(time.Until(s.expires), func() {
		t.session.CompareAndSwap(s, nil)
		s.clear()
	})
}

func (s *traceSession) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped.Store(true)
	s.live, s.rows, s.dropped = nil, nil, 0
}

func (s *traceSession) alias(key string) string {
	if key == "" || key == "system" {
		return "unknown"
	}
	if name := s.lanes[key]; name != "" {
		return name
	}
	return "x" + s.tag(key)
}

func (s *traceSession) tag(key string) string {
	return strconv.FormatUint(maphash.String(s.seed, strings.ToLower(key)), 16)
}

func (s *traceSession) commit(x *traceSpan, r traceRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x != nil {
		if x.finished {
			return
		}
		x.finished = true
	}
	delete(s.live, x)
	if s.stopped.Load() || !time.Now().Before(s.expires) {
		return
	}
	s.appendLocked(r)
}

func (s *traceSession) appendLocked(r traceRow) {
	if len(s.rows) < traceLimit {
		s.rows = append(s.rows, r)
	} else {
		s.rows[s.dropped%traceLimit] = r
		s.dropped++
	}
}

// Metadata is copied on stage transitions. The pumps only publish atomic
// counters. A stop freezes unfinished connections without closing them.
func (x *traceSpan) publish() {
	s := x.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if x.finished || s.stopped.Load() || !time.Now().Before(s.expires) {
		return
	}
	if _, exists := s.live[x]; exists || len(s.live) < traceLimit {
		s.live[x] = x.row
	} else {
		x.finished = true
		s.untracked++
	}
}

func (s *traceSession) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped.Store(true)
	for x, r := range s.live {
		s.appendLocked(x.snapshot(r, "in-flight"))
	}
	s.live = nil
}

func (s *traceSession) report() traceReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := traceReport{Session: s.id, Active: !s.stopped.Load(), ExpiresMS: s.expires.UnixMilli(), Dropped: s.dropped}
	n := s.dropped % traceLimit
	r.Dropped += s.untracked
	r.Rows = append(r.Rows, s.rows[n:]...)
	r.Rows = append(r.Rows, s.rows[:n]...)
	for x, row := range s.live {
		r.Rows = append(r.Rows, x.snapshot(row, "in-flight"))
	}
	if over := len(r.Rows) - traceLimit; over > 0 {
		r.Rows = r.Rows[over:]
		r.Dropped += over
	}
	return r
}

type traceKey struct{}
type traceSpan struct {
	finished            bool // protected by s.mu, including callbacks that outlive RoundTrip
	s                   *traceSession
	start               time.Time
	row                 traceRow
	first, last, rx, tx atomic.Int64
	closeUS             atomic.Int64
	ops                 atomic.Int32
	end                 atomic.Pointer[string]
	once                sync.Once
}

func (s *traceSession) begin(kind, parent, site string) *traceSpan {
	if s == nil || s.stopped.Load() || !time.Now().Before(s.expires) {
		return nil
	}
	now := time.Now()
	r := traceRow{Kind: kind, ID: traceID(), Parent: parent, Lane: "unknown", StartedMS: now.UnixMilli(), DialUS: -1, ReadyUS: -1, CloseUS: -1, FirstUS: -1, BodyUS: -1, LastUS: -1}
	if site != "" {
		r.Site = s.tag(site)
	}
	return &traceSpan{s: s, start: now, row: r}
}

func (x *traceSpan) us() int64 { return time.Since(x.start).Microseconds() }

func (x *traceSpan) received(n int) {
	if n > 0 {
		t := x.us() + 1 // reserve zero for "no data", including sub-microsecond reads
		x.first.CompareAndSwap(0, t)
		x.last.Store(t)
		x.rx.Add(int64(n))
	}
}

func (x *traceSpan) snapshot(r traceRow, reason string) traceRow {
	r.End = reason
	r.RX, r.TX = x.rx.Load(), x.tx.Load()
	if r.Kind == "http" {
		r.BodyUS = x.first.Load() - 1
	} else {
		r.FirstUS = x.first.Load() - 1
	}
	r.LastUS = x.last.Load() - 1
	r.CloseUS = x.closeUS.Load() - 1
	if reason != "in-flight" && (r.Kind == "wire" || r.Kind == "shared") {
		r.NoReply = r.RX == 0 && r.TX > 0
	}
	r.TotalUS = x.us()
	return r
}

func (x *traceSpan) finish(reason string) {
	x.s.commit(x, x.snapshot(x.row, reason))
}

func traceEnd(err error) string {
	var peerErr peerDialFailure
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "cancel"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, io.EOF):
		return "eof"
	case errors.Is(err, errExitDestination):
		return "destination"
	case errors.Is(err, errPeerUnclassified):
		return "unclassified"
	case errors.As(err, &peerErr):
		return string(peerErr)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	if code := issueCode(err); code != "" {
		return code
	}
	return "error"
}

func (x *traceSpan) selected(e exit) {
	if x == nil {
		return
	}
	x.row.Lane = x.s.alias(e.key)
	x.row.Path = "local"
	if e.peer != nil {
		x.row.Path = "peer"
	}
	x.publish()
}

func (x *traceSpan) dial(at time.Time, err error) {
	if x == nil {
		return
	}
	x.row.DialUS = time.Since(at).Microseconds()
	if err != nil {
		x.finish(traceEnd(err))
		return
	}
	x.row.ReadyUS = x.us()
	x.ops.Store(1)
	x.publish()
}

func (x *traceSpan) ended(err error) {
	if err != nil {
		if x.closeUS.Load() != 0 && (errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)) {
			return
		}
		reason := traceEnd(err)
		x.end.CompareAndSwap(nil, &reason)
	}
}

// The close owner and both directions can finish in any order. Never
// block Close waiting for a Read which itself needs Close to return.
func (x *traceSpan) release() {
	if x.ops.Add(-1) != 0 {
		return
	}
	x.once.Do(func() {
		reason := "closed"
		if e := x.end.Load(); e != nil {
			reason = *e
		}
		if x.rx.Load() == 0 && x.tx.Load() > 0 && reason == "closed" && x.row.Cause == "" {
			reason = "no-reply"
		}
		x.finish(reason)
	})
}
