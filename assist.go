package main

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mouseshuo/LinkFlow/internal/assist"
)

// The public view uses only device IDs already in the authenticated roster.
// Generation scopes voluntary member samples to one in-memory policy.
type assistView struct {
	Mode, Phase, Reason, Target string
	Available                   bool
	Hold                        bool   `json:",omitempty"`
	Generation                  uint64 `json:",omitempty"`
	Helpers, Busy, Unknown      []string
	RouterClients               *int `json:",omitempty"`
}

type assistControl struct {
	enabled                        bool
	gen                            uint64
	actor                          string
	start, quietSince, requestedAt time.Time
	confirmed, want                string
	candidate                      string
	uncertain                      bool
	plan                           assist.Plan
	election                       assist.Election
	until                          map[string]time.Time
	admitted                       map[string]uint64
	failed                         map[string]time.Time
	lastFailure                    time.Time
	previous                       map[string]relaySample
}

type relaySample struct {
	deviceReading
	rx int64
}

func (old relaySample) normalize(reading deviceReading, rx int64) relaySample {
	v := &reading.load
	dt := reading.at.Sub(old.at)
	if old.session != 0 && old.session == reading.session {
		switch {
		case v.Seq == old.load.Seq:
			// A dashboard poll is not an independent activity sample.
			return old
		case v.Seq > old.load.Seq && dt >= time.Second && dt <= assist.Fresh && rx > old.rx:
			// Remove only whole rate bands common to both directions.
			rate := float64(rx-old.rx) / dt.Seconds() / assist.Unit
			both := min(v.Down, v.Up, uint32(min(rate, 1<<20)))
			v.Down -= both
			v.Up -= both
			v.Relay = both
		}
	}
	return relaySample{reading, rx}
}

func isNativeLane(id string) bool { return strings.HasPrefix(id, "system-") }

func (a *controller) assistViewLocked(s snapshot) *assistView {
	u := &a.assist
	v := &assistView{Mode: "manual", Phase: "manual", Available: !s.Unified || s.nativeAssist, Hold: true, Target: s.Target,
		Helpers: []string{}, Busy: []string{}, Unknown: []string{}}
	if !v.Available {
		v.Reason = "主机调度服务需升级后才能自动选择空闲设备"
	}
	if u.enabled {
		v.Mode, v.Generation = "auto", u.gen
		v.Phase, v.Reason = u.plan.Phase, u.plan.Reason
		for _, id := range u.plan.Helpers {
			if id != s.Target && id != s.Pending && id != u.want && slices.ContainsFunc(s.Lanes, func(l laneView) bool { return l.Owner == id && l.Available }) {
				v.Helpers = append(v.Helpers, id)
			}
		}
		v.Busy = append(v.Busy, u.plan.Busy...)
		v.Unknown = append(v.Unknown, u.plan.Unknown...)
		v.RouterClients = u.plan.RouterClients
		if u.want != "" {
			v.Target = u.want
			v.Phase = "switching"
			v.Reason = "等待新设备确认接收加速"
		}
		if !v.Available || !s.Online {
			v.Helpers = nil
			v.RouterClients = nil
			v.Phase = "unavailable"
			v.Reason = "等待主机调度服务恢复，暂不切换"
		}
	}
	return v
}

func (a *controller) refreshAssistLocked() {
	if a.unifiedHost() {
		select {
		case a.desktop.pool.wake <- struct{}{}:
		default:
		}
	}
	a.notify()
}

func (a *controller) disableAssistLocked(why string) {
	if !a.assist.enabled {
		return
	}
	a.assist = assistControl{}
	a.assistAwaiting.Store(false)
	a.localUsage = deviceReading{}
	for _, p := range a.peers {
		p.usage = deviceReading{}
	}
	a.eventLocked("调度", why)
	a.refreshAssistLocked()
}

func (a *controller) mayAssistLocked(actor string) bool {
	if a.solo || a.legacy != nil || a.quitting || a.cfg.Parent != nil || a.ctx.Err() != nil {
		return false
	}
	if actor == "" {
		return true
	}
	m, ok := a.cfg.Members[actor]
	return ok && m.Manage
}

// Called with assistGate held. A restart always returns to manual operation.
func (a *controller) setAssist(mode, actor string) error {
	a.mu.Lock()
	if !a.mayAssistLocked(actor) {
		a.mu.Unlock()
		return errors.New("只有主机或获准管理的成员可以更改加速策略")
	}
	if mode == "manual" {
		a.disableAssistLocked("已回到指定设备，保留当前接收端")
		a.mu.Unlock()
		return nil
	}
	if mode != "auto" {
		a.mu.Unlock()
		return errors.New("未知加速策略")
	}
	if a.assist.enabled {
		a.mu.Unlock()
		return nil
	}
	s := a.snapshotLocked()
	if s.Mode != "pool" {
		// Close the gap between the quiet check and the mode change.
		// File starts and stream reservations check this flag too.
		a.assistChanging.Store(true)
		defer a.assistChanging.Store(false)
	}
	a.mu.Unlock()
	if !s.Online || s.Busy || s.Pending != "" || s.Issue != "" || s.Assist == nil || !s.Assist.Available {
		return errors.New("暂不能开启空闲互助，请确认主机就绪并支持自动切换")
	}
	if s.Mode != "pool" {
		if s.Connections != 0 || a.openFlows.Load() != 0 || a.filesBusy() {
			return errors.New("请等当前下载和连接结束后再切换到多路加速")
		}
		if err := a.routeControl(command{Op: "mode", Mode: "pool"}, actor); err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.mayAssistLocked(actor) {
		return errors.New("设备组或管理权限已更改")
	}
	a.usageEpoch++
	a.assist = assistControl{enabled: true, actor: actor, gen: a.usageEpoch, start: time.Now(), confirmed: s.Target,
		failed: make(map[string]time.Time), plan: assist.Plan{Phase: "waiting", Reason: "正在收集设备用量，暂不切换"}}
	a.eventLocked("调度", "已开启空闲互助，保留现有下载")
	a.refreshAssistLocked()
	return nil
}

// Check the policy again at admission, independently of cached UI state.
// The receiver can still use its own connection, never an unauthorized exit.
func (a *controller) canHelpLocked(id, target string, now time.Time) bool {
	u := &a.assist
	if !u.enabled || id == target {
		return true
	}
	if id == a.pending || id == u.want || !now.Before(u.until[id]) {
		return false
	}
	if id == a.cfg.Local.ID {
		return a.localUsage.session == u.gen && a.localUsage.fresh(now) && a.localUsage.load.Idle(true)
	}
	if p := a.peers[id]; p != nil && !(a.unifiedHost() && a.desktop.pool.mapped(id)) {
		return u.admitted[id] != 0 && u.admitted[id] == p.usage.session && p.share && p.usage.fresh(now) && p.usage.load.Idle(true)
	}
	return true
}

func (a *controller) filesBusy() bool {
	return a.download.view().Running || a.unifiedHost() && a.desktop.engine.download.view().Running
}

// New files must wait for the selected backend's first confirmed snapshot,
// even after the short admission lock has been released for normal traffic.
func (a *controller) fileHandoff() bool {
	return a.assistChanging.Load() || a.assistAwaiting.Load()
}

func (a *controller) clearHandoffLocked() {
	u := &a.assist
	u.want, u.candidate, u.uncertain = "", "", false
	u.requestedAt = time.Time{}
	a.assistAwaiting.Store(false)
}

// A lost receiver is different from a manual control request. The portable
// overlay is off when the native host owns the pool. Standalone groups must
// keep their own pool enabled and still wait for release acknowledgments.
func (a *controller) receiverLostLocked(id, reason string) {
	if !a.assist.enabled || !a.mayAssistLocked(a.assist.actor) || a.issue != "" {
		a.fallbackLocked(reason + "，加速已暂停。")
		return
	}
	pending := id != "" && id == a.pending
	a.fallbackLocked(reason + "，已请求恢复主机接收。")
	if !a.unifiedHost() {
		a.mode = "pool"
	}
	a.recoverReceiverLocked(id, pending, time.Now())
}

func (a *controller) recoverReceiverLocked(id string, failed bool, now time.Time) {
	u := &a.assist
	u.confirmed, u.quietSince = a.cfg.Local.ID, time.Time{}
	u.until, u.admitted = nil, nil
	if failed && !u.uncertain {
		if u.candidate != "" {
			id = u.candidate
		}
		a.assistFailedLocked(id, now)
	} else {
		a.clearHandoffLocked()
		u.election.Changed(now)
		u.plan = assist.Plan{Phase: "holding", Reason: "接收端已断开，正在恢复主机接收"}
	}
	a.refreshAssistLocked()
}

func (a *controller) deviceLoadsLocked(s snapshot, now time.Time) []assist.Device {
	u := &a.assist
	out := make([]assist.Device, 0, len(s.Devices))
	// A native relay's LAN traffic can include the same download in both
	// directions. Never discount a one-sided download on the receiver.
	totals := make(map[string]int64)
	previous := make(map[string]relaySample)
	for _, l := range s.Lanes {
		if l.Rx >= 0 && isNativeLane(l.ID) {
			totals[l.Owner] += l.Rx
		}
	}
	for _, d := range s.Devices {
		reading := s.nativeLoad[d.ID]
		if d.ID == s.LocalID {
			reading = a.localUsage
		} else if p := a.peers[d.ID]; p != nil && p.usage.fresh(now) && (!reading.fresh(now) || p.usage.load.Running) {
			reading = p.usage
		}
		v := reading.load
		if reading.at.Before(u.start) || !reading.fresh(now) {
			v = assist.Load{}
		}
		if v.Valid() && d.SystemDevice && !v.Gateway && d.ID != s.Target && d.ID != s.LocalID {
			norm := u.previous[d.ID].normalize(reading, totals[d.ID])
			reading, v = norm.deviceReading, norm.load
			previous[d.ID] = norm
		}
		out = append(out, assist.Device{ID: d.ID, Online: d.Online, Ready: d.Ready && !now.Before(u.failed[d.ID]), Share: d.Share,
			Load: v, Sampled: reading.at, Session: reading.session})
	}
	u.previous = previous
	return out
}

func (a *controller) advanceAssist(now time.Time) {
	a.assistGate.Lock()
	defer a.assistGate.Unlock()
	a.mu.Lock()
	u := &a.assist
	if !u.enabled {
		a.mu.Unlock()
		return
	}
	s := a.snapshotLocked()
	if !a.mayAssistLocked(u.actor) || s.Online && !s.Busy && s.Pending == "" && s.Mode != "pool" && now.Sub(u.start) > 12*time.Second {
		a.disableAssistLocked("网络模式或权限已变化，空闲互助已停止")
		a.mu.Unlock()
		return
	}
	if !s.Online || s.Mode != "pool" || s.Assist == nil || !s.Assist.Available {
		u.quietSince = time.Time{}
		u.until = nil
		u.plan = assist.Plan{Phase: "unavailable", Reason: "等待主机及多路加速就绪"}
		a.mu.Unlock()
		return
	}
	if u.want != "" && !s.Busy && s.Pending == "" {
		if s.Target == u.want && activeReceiver(s) {
			u.confirmed = s.Target
			a.clearHandoffLocked()
			u.election.Changed(now)
			u.quietSince = time.Time{}
		} else if now.Sub(u.requestedAt) > 12*time.Second {
			if u.uncertain {
				a.controlUnavailableLocked(now)
			} else {
				a.assistFailedLocked(u.candidate, now)
			}
			a.mu.Unlock()
			return
		}
	} else if u.want == "" && s.Target != u.confirmed && !s.Busy && s.Pending == "" && activeReceiver(s) {
		if s.nativeFallback && s.Target == s.HostID {
			a.recoverReceiverLocked(u.confirmed, false, now)
		} else {
			a.disableAssistLocked("接收端已由其他控制端更改，保留手动选择")
		}
		a.mu.Unlock()
		return
	}
	devices := a.deviceLoadsLocked(s, now)
	// An unrelated LAN copy can make the receiver ineligible to lend,
	// but must not pin it as the only target. Protect all routed sockets
	// and file jobs; the election compares the remaining demand scores.
	quiet := !s.Busy && s.Pending == "" && u.want == "" && s.Issue == "" && activeReceiver(s) &&
		a.openFlows.Load() == 0 && s.Connections == 0 && !a.filesBusy() &&
		slices.ContainsFunc(devices, func(d assist.Device) bool {
			return d.ID == s.Target && d.Load.Valid() && !d.Load.Running && !d.Sampled.After(now) && now.Sub(d.Sampled) <= assist.Fresh
		})
	if !quiet {
		u.quietSince = time.Time{}
	} else if u.quietSince.IsZero() {
		u.quietSince = now
	}
	blocked := !quiet || now.Sub(u.quietSince) < quietBeforeChange
	plan := u.election.Decide(now, devices, s.Target, blocked)
	if blocked && !s.Busy && s.Pending == "" && u.want == "" {
		// Being busy prevents a handoff; it does not prevent helpers
		// serving an already confirmed receiver.
		serving := activeReceiver(s) && s.Issue == "" && len(plan.Helpers) != 0 &&
			slices.ContainsFunc(devices, func(d assist.Device) bool {
				return d.ID == s.Target && d.Load.Valid() && (d.Load.Running || d.Load.Web && d.Load.Down >= 8 || d.Load.Clients > 0)
			})
		if serving {
			plan.Phase, plan.Reason = "active", "保留正在用网的接收端，空闲设备可协助新连接"
		} else if s.Connections != 0 || a.openFlows.Load() != 0 || a.filesBusy() {
			plan.Reason = "等待现有连接和文件下载结束"
		} else if !quiet {
			plan.Reason = "当前接收端尚未确认空闲，保留原有网络"
		} else {
			plan.Reason = "正在确认当前接收端没有需要保护的连接"
		}
	}
	prev := u.plan.Helpers
	u.plan = plan
	u.until = make(map[string]time.Time, len(plan.Helpers))
	u.admitted = make(map[string]uint64, len(plan.Helpers))
	for _, d := range devices {
		if slices.Contains(plan.Helpers, d.ID) {
			u.until[d.ID] = d.Sampled.Add(assist.Fresh)
			u.admitted[d.ID] = d.Session
		}
	}
	if !slices.Equal(prev, plan.Helpers) {
		a.refreshAssistLocked()
	}
	if plan.Next == "" {
		a.mu.Unlock()
		return
	}
	// Moving would turn the current target into a possible donor. At least
	// one distinct authorized provider must exist after the handoff.
	if len(plan.Helpers) == 0 && !slices.ContainsFunc(devices, func(d assist.Device) bool { return d.ID == s.Target && d.Share && d.Load.Idle(false) }) {
		u.plan.Phase, u.plan.Reason = "waiting", "暂时没有空闲且已共享的协助设备"
		a.mu.Unlock()
		return
	}
	next := plan.Next
	if a.unifiedHost() && next != s.HostID && s.Target != s.HostID {
		// Crossing between the system service and the portable pool must
		// release the old receiver first. Re-evaluate after confirmation.
		isSystem := func(id string) bool {
			return slices.ContainsFunc(s.Devices, func(d device) bool { return d.ID == id && d.SystemDevice })
		}
		if isSystem(next) != isSystem(s.Target) {
			next = s.HostID
		}
	}
	// Publish the intent before releasing mu. A disconnect or immediate
	// acknowledgment can arrive on another goroutine during switchIdle.
	a.assistChanging.Store(true)
	a.assistAwaiting.Store(true)
	u.want, u.candidate, u.requestedAt = next, plan.Next, now
	a.mu.Unlock()
	defer a.assistChanging.Store(false)
	err := errAssistBusy
	if !a.filesBusy() {
		err = a.switchIdle(s, next)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !u.enabled || u.want != next || u.requestedAt != now {
		return
	}
	if a.unifiedHost() {
		a.desktop.engine.notify()
	}
	if err != nil {
		if errors.Is(err, errAssistUnconfirmed) {
			u.uncertain = true
			a.refreshAssistLocked()
			return
		}
		if errors.Is(err, errAssistControl) {
			a.controlUnavailableLocked(now)
			return
		}
		if errors.Is(err, errAssistBusy) {
			a.clearHandoffLocked()
			u.plan.Phase, u.plan.Reason = "holding", "检测到新连接或状态变化，已保留当前设备"
			u.quietSince = time.Time{}
			return
		}
		a.assistFailedLocked(plan.Next, now)
		return
	}
	a.refreshAssistLocked()
}

const quietBeforeChange = 12 * time.Second

var errAssistBusy = errors.New("接收设备已繁忙或切换条件已变化")
var errAssistUnconfirmed = errors.New("主机切换结果待确认")
var errAssistControl = errors.New("未能连接调度服务")

func (a *controller) controlUnavailableLocked(now time.Time) {
	a.clearHandoffLocked()
	u := &a.assist
	u.election.Changed(now)
	u.quietSince = time.Time{}
	u.plan = assist.Plan{Phase: "holding", Reason: "主机没有确认切换，稍后重新检查用量"}
	a.refreshAssistLocked()
}

func activeReceiver(s snapshot) bool {
	return slices.ContainsFunc(s.Devices, func(d device) bool { return d.ID == s.Target && d.Online && d.Active })
}

func (a *controller) assistFailedLocked(id string, now time.Time) {
	u := &a.assist
	a.clearHandoffLocked()
	if !u.lastFailure.IsZero() && now.Sub(u.lastFailure) < 30*time.Minute {
		a.disableAssistLocked("自动切换连续未完成，已回到指定设备")
		return
	}
	u.failed[id] = now.Add(10 * time.Minute)
	u.lastFailure = now
	u.plan = assist.Plan{Phase: "holding", Reason: "候选设备未确认，已暂停向它切换"}
	u.until = nil
	u.election.Changed(now)
	a.eventLocked("调度", "自动切换未确认，该候选设备暂停十分钟")
}

func (a *controller) switchIdle(prev snapshot, id string) error {
	if a.unifiedHost() {
		return a.desktop.selectIdle(prev, id)
	}
	expected := selected(prev)
	return a.groupControl(command{Op: "select", ID: id, expect: &expected, onlyIdle: true}, "")
}
