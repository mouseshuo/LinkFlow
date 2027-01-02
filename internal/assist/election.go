// Package assist chooses a single receiver. It does not dial, switch networks,
// change sharing permissions or migrate an existing connection.
package assist

import (
	"slices"
	"time"
)

const (
	Fresh      = 9 * time.Second
	IdleFor    = 12 * time.Second
	ConfirmFor = 8 * time.Second
	HoldFor    = 45 * time.Second
	Unit       = 32 * 1024 // coarse bytes per second, never raw interface counters
)

// Load is only a short-lived, per-device aggregate. A missing sample means
// unknown, including for peers that speak the older heartbeat protocol.
type Load struct {
	Seq               uint64
	Down, Up          uint32
	Relay             uint32 `json:",omitempty"`
	Web               bool   `json:",omitempty"`
	Running           bool
	Gateway           bool
	IdleUnknown       bool `json:",omitempty"`
	Clients, NewFlows int
}

func (v Load) Valid() bool {
	return v.Seq != 0 && v.Down <= 1<<20 && v.Up <= 1<<20 && v.Relay <= 1<<20 &&
		v.Clients >= 0 && v.Clients <= 2048 && v.NewFlows >= 0 && v.NewFlows <= 8192 &&
		(v.Gateway || v.Clients == 0 && v.NewFlows == 0) &&
		(!v.IdleUnknown || v.Gateway && v.Clients == 0 && v.NewFlows == 0)
}

// Idle uses the strict thresholds for first admission. A granted provider
// has also carried headers, ACKs and tunnel framing on both physical links.
// Allow bounded residual overhead only while that forwarding is measured.
func (v Load) Idle(helping bool) bool {
	if !v.Valid() || v.Running || v.Clients != 0 || v.IdleUnknown {
		return false
	}
	var tolerance uint32
	if helping && !v.Gateway {
		tolerance = (v.Relay + 9) / 10
	}
	return v.Down <= max(2, tolerance) && v.Up <= max(1, tolerance)
}

type Device struct {
	ID                   string
	Online, Ready, Share bool
	Load                 Load
	Sampled              time.Time
	// A different authenticated session must earn idle eligibility again.
	Session uint64
}

type Plan struct {
	Next                   string
	Phase, Reason          string
	Helpers, Busy, Unknown []string
	RouterClients          *int
}

type history struct {
	load          Load
	session, seq  uint64
	at, idleSince time.Time
	score         uint32
	busy          bool
	helping       bool
}

type Election struct {
	history           map[string]history
	leader            string
	first, lastSwitch time.Time
	samples           int
	lastSeq           uint64
}

func (e *Election) clearLeader() {
	e.leader = ""
	e.samples, e.lastSeq = 0, 0
	e.first = time.Time{}
}

// Changed is called after a request has been accepted or a user selection observed.
func (e *Election) Changed(now time.Time) {
	e.clearLeader()
	e.lastSwitch = now
}

func (e *Election) observe(now time.Time, d Device) (history, bool) {
	v := d.Load
	if !v.Valid() || d.Sampled.IsZero() || d.Sampled.After(now) || now.Sub(d.Sampled) > Fresh {
		delete(e.history, d.ID)
		return history{}, false
	}
	h := e.history[d.ID]
	if h.session == d.Session && h.seq == v.Seq {
		return h, now.Sub(h.at) <= Fresh
	}
	if h.session != d.Session || now.Sub(h.at) > Fresh || v.Seq < h.seq {
		if d.ID == e.leader {
			e.clearLeader()
		}
		h = history{session: d.Session}
	}
	// A phone uploading a backup is busy, but it is not a download receiver.
	// A gateway needs evidence of recent qualifying clients, never ARP presence.
	idle := v.Idle(h.helping && d.Share)
	score := v.Down
	if v.Gateway {
		if v.Clients == 0 {
			score = 0
		} else if v.NewFlows >= 2 {
			score = max(score, uint32(8+min(16, v.NewFlows)))
		}
	} else if !v.Web || idle || v.Relay > 0 {
		// Interface counters alone include LAN copies and forwarded data.
		// They can veto sharing but cannot prove a local web download.
		score = 0
	}
	if score < 8 {
		score = 0
	}
	if v.Running && !v.Gateway {
		score = max(score, 64)
	}
	if h.seq == 0 || score == 0 || h.score == 0 {
		h.score = score
	} else {
		h.score = (h.score + 2*score) / 3
	}
	if idle {
		if h.idleSince.IsZero() {
			h.idleSince = d.Sampled
		}
	} else {
		h.idleSince = time.Time{}
	}
	h.busy = !idle
	h.load = v
	h.seq, h.at = v.Seq, d.Sampled
	e.history[d.ID] = h
	return h, true
}

// Decide is called with a host-monotonic clock and a stable device order.
// Callers independently recheck authorization and readiness at commit time.
func (e *Election) Decide(now time.Time, devices []Device, target string, blocked bool) Plan {
	if e.history == nil {
		e.history = make(map[string]history)
	}
	plan := Plan{Phase: "waiting", Reason: "正在识别各设备的用量"}
	seen := make(map[string]bool, len(devices))
	var best, current uint32
	var leader string
	var leaderSeq uint64
	var running bool
	for _, d := range devices {
		if d.ID == "" || seen[d.ID] || !d.Online {
			continue
		}
		seen[d.ID] = true
		h, ok := e.observe(now, d)
		if !ok {
			plan.Unknown = append(plan.Unknown, d.ID)
			continue
		}
		if h.load.Gateway && !h.load.IdleUnknown {
			if plan.RouterClients == nil {
				plan.RouterClients = new(int)
			}
			*plan.RouterClients += h.load.Clients
		}
		h.helping = false
		if d.ID == target {
			current = h.score
			running = h.load.Running
		} else if h.load.IdleUnknown {
			plan.Unknown = append(plan.Unknown, d.ID)
		} else if h.busy {
			plan.Busy = append(plan.Busy, d.ID)
		} else if d.Share && !h.idleSince.IsZero() && h.at.Sub(h.idleSince) >= IdleFor {
			plan.Helpers = append(plan.Helpers, d.ID)
			h.helping = true
		}
		e.history[d.ID] = h
		if d.Ready && h.score >= 8 && (h.score > best || h.score == best && d.ID == target) {
			best, leader, leaderSeq = h.score, d.ID, h.seq
		}
	}
	for id := range e.history {
		if !seen[id] {
			delete(e.history, id)
		}
	}
	// New selections never interrupt a known file or a pending transition.
	switch {
	case blocked || running:
		e.clearLeader()
		plan.Phase, plan.Reason = "holding", "当前传输或切换尚未结束，保留接收设备"
	case leader == "":
		e.clearLeader()
		if len(plan.Unknown) < len(seen) {
			plan.Reason = "等待持续的下载需求，保留当前接收设备"
		}
	case leader == target || best < current+max(2, current/3):
		e.clearLeader()
		plan.Phase, plan.Reason = "active", "当前接收设备优先，忙碌设备使用自己的网络"
	case !e.lastSwitch.IsZero() && now.Sub(e.lastSwitch) < HoldFor:
		e.clearLeader()
		plan.Phase, plan.Reason = "holding", "刚刚切换，正在确认需求是否稳定"
	default:
		if e.leader != leader {
			e.clearLeader()
			e.first, e.leader = now, leader
		}
		if e.lastSeq != leaderSeq {
			e.samples++
			e.lastSeq = leaderSeq
		}
		plan.Reason = "正在确认新的下载需求"
		if e.history[leader].at.Sub(e.first) >= ConfirmFor && e.samples >= 2 {
			plan.Next = leader
			plan.Phase, plan.Reason = "switching", "正在请求切换到需求较大的设备"
			// A newly selected receiver is never counted as its own helper.
			plan.Helpers = slices.DeleteFunc(plan.Helpers, func(id string) bool { return id == leader })
		}
	}
	return plan
}
