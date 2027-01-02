package main

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// One empty, authenticated data stream covers the receiver's directly
// dialed sockets and the gaps between requests of a local file. A stream
// has no destination or payload. Its lifetime is independent of sharing.
type receiverHold struct {
	session  *yamux.Session
	scope    context.Context
	revision uint64
	stream   net.Conn
	users    int
}

type receiverHolds struct {
	mu      sync.Mutex
	current *receiverHold
}

// Call with the host controller locked. This is the same exclusion point
// used by a routed connection. A snapshot of counters cannot replace it.
func (a *controller) admitHoldLocked(p *peer, revision uint64) (context.Context, bool) {
	if a.legacy != nil || a.cfg.Parent != nil || a.quitting || a.fileHandoff() || a.revision != revision ||
		a.mode != "pool" || a.target != p.id.ID || a.pending != "" || a.peers[p.id.ID] != p ||
		!p.lease || !p.active || !p.ready || time.Since(p.seen) >= 12*time.Second {
		return nil, false
	}
	a.openFlows.Add(1)
	return a.forward.ctx, true
}

func (a *controller) serveHold(s *yamux.Stream, scope context.Context) {
	defer a.openFlows.Add(-1)
	if err := frame(s, wire{OK: true}); err != nil {
		return
	}
	s.SetDeadline(time.Time{})
	stop := context.AfterFunc(scope, func() { s.SetReadDeadline(time.Now()) })
	defer stop()
	var end [1]byte
	_, _ = s.Read(end[:])
}

// No controller lock is held over a round trip. The first owner opens a
// reservation. Concurrent file ranges share it until the last owner exits.
func (h *receiverHolds) acquire(ctx, scope context.Context, session *yamux.Session, revision uint64) (func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if session == nil || session.IsClosed() || scope.Err() != nil || ctx.Err() != nil {
		return nil, errAssistBusy
	}
	r := h.current
	if r == nil || r.scope != scope || r.session != session || r.revision != revision {
		s, err := session.OpenStream()
		if err != nil {
			return nil, errAssistBusy
		}
		deadline := time.Now().Add(3 * time.Second)
		if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
			deadline = t
		}
		s.SetDeadline(deadline)
		if err := frame(s, wire{Kind: "hold", Ack: revision}); err != nil {
			s.Close()
			return nil, errAssistBusy
		}
		reply, err := readFrame(s, 1024)
		if err != nil || !reply.OK || scope.Err() != nil || ctx.Err() != nil {
			s.Close()
			return nil, errAssistBusy
		}
		s.SetDeadline(time.Time{})
		r = &receiverHold{session: session, scope: scope, revision: revision, stream: s}
		h.current = r
	}
	r.users++
	return sync.OnceFunc(func() {
		h.mu.Lock()
		r.users--
		last := r.users == 0
		if last && h.current == r {
			h.current = nil
		}
		h.mu.Unlock()
		if last {
			r.stream.Close()
		}
	}), nil
}
