package main

import (
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// The mapping lives in the desktop's private binding. A display name can
// never claim another machine's identity, controls or bandwidth.
type groupPool struct {
	next        command
	actor       string
	until       time.Time
	ids         map[string]string
	changes     sync.Mutex
	wake        chan struct{}
	listener    net.Listener
	secret      string
	mu          sync.Mutex
	renewing    chan struct{}
	renewLend   bool
	serial      uint64 // serializes versioned lease changes under changes
	accepted    uint64
	assistLease bool
	gatewayKey  string            // protected by the group controller mutex
	receipts    map[string]string // live callback digest to authenticated member lane, under mu
	refreshed   time.Time
	lending     bool
}

func (d *desktopSystem) enableGroup(opts desktopBinding) error {
	if opts.GroupHost == "" {
		return nil
	}
	if !goodID(opts.GroupHost) || opts.Host == "" {
		return errors.New("设备组主机标识无效")
	}
	a := d.group
	if a.cfg.Local.ID != opts.GroupHost || a.cfg.Parent != nil || opts.Local != opts.Host || a.cfg.Backend != "manual" || a.cfg.Listen == "" {
		return errors.New("请在原设备组主机上启用合并")
	}
	host, _, _ := net.SplitHostPort(d.engine.legacy.address)
	if host != "127.0.0.1" {
		return errors.New("合并需要本机调度服务")
	}
	p := &groupPool{ids: map[string]string{opts.Host: opts.GroupHost}, secret: strings.ToUpper(digest(randText(32)))}
	seen := map[string]bool{opts.GroupHost: true}
	for key, id := range opts.GroupMembers {
		if !classicID.MatchString(key) || key == opts.Host || !goodID(id) || seen[id] || opts.Names[key] == "" {
			return errors.New("设备组身份映射无效")
		}
		p.ids[key] = id
		seen[id] = true
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	p.listener = l
	p.wake = make(chan struct{}, 1)
	d.pool = p
	return nil
}

func (p *groupPool) id(key string) string {
	if key == "" {
		return ""
	}
	if id := p.ids[key]; id != "" {
		return id
	}
	return "system-" + key
}

func (a *controller) unifiedHost() bool { return a.desktop != nil && a.desktop.pool != nil }

func (p *groupPool) mapped(id string) bool {
	for _, v := range p.ids {
		if v == id {
			return true
		}
	}
	return false
}

// The system inventory and its counters are authoritative. Only additional
// paired endpoints are appended. Standby peers stay visible with sharing off.
func (d *desktopSystem) combine(s, sys snapshot) snapshot {
	p := d.pool
	s.Unified = true
	s.nativeAssist = sys.nativeAssist
	s.nativeFallback = sys.nativeFallback
	s.nativeRev, s.nativeSkip = sys.nativeRev, sys.nativeSkip
	if len(sys.nativeLoad) > 0 {
		s.nativeLoad = make(map[string]deviceReading, len(sys.nativeLoad))
		for k, v := range sys.nativeLoad {
			s.nativeLoad[p.id(k)] = v
		}
	}
	extra := s.Devices
	s.Devices = nil
	s.Lanes = append([]laneView(nil), sys.Lanes...)
	for i := range s.Lanes {
		s.Lanes[i].Owner = p.id(s.Lanes[i].Owner)
		s.Lanes[i].ID = "system-" + s.Lanes[i].ID
	}
	for _, v := range sys.Devices {
		v.ID = p.id(v.ID)
		v.SystemDevice = true
		s.Devices = append(s.Devices, v)
	}
	for _, v := range extra {
		if !sys.Online || !p.mapped(v.ID) {
			if peer := d.group.peers[v.ID]; peer != nil && peer.gateway {
				v.Ready = false
				v.Status = "仅提供出口"
			}
			s.Devices = append(s.Devices, v)
		}
	}
	var linked []device
	for _, v := range s.Linked {
		if !p.mapped(v.ID) {
			linked = append(linked, v)
		}
	}
	s.Linked = linked
	s.Adaptive = sys.Adaptive
	s.Extra = sys.Extra
	s.Bridge = sys.Bridge
	s.Bridge.Target = p.id(sys.Bridge.Target)
	s.SampleMS = sys.SampleMS
	s.Rx = sys.Rx
	s.Tx = sys.Tx
	s.DownMbps = sys.DownMbps
	s.UpMbps = sys.UpMbps
	s.Connections = sys.Connections
	s.Started = sys.Started
	s.Events = append(append([]event(nil), s.Events...), sys.Events...)
	sort.SliceStable(s.Events, func(i, j int) bool { return s.Events[i].At.After(s.Events[j].At) })
	if len(s.Events) > 200 {
		s.Events = s.Events[:200]
	}
	s.Busy = s.Busy || sys.Busy || p.next.ID != ""
	remote := s.Mode == "pool" && (s.Pending != "" || s.Target != s.HostID)
	if remote && sys.Online && sys.Target == sys.HostID && sys.Mode == "pool" && sys.Pending == "" {
		if v := d.group.peers[s.Target]; v != nil && s.Pending == "" && v.share && v.active && v.ready && v.receiver != nil && time.Since(v.seen) < 9*time.Second {
			s.Lanes = append(s.Lanes, *v.receiver)
			s.Connections += v.receiver.Active
		}
		for i := range s.Devices {
			if s.Devices[i].SystemDevice {
				s.Devices[i].Active = false
			}
		}
	} else {
		s.Mode = sys.Mode
		s.Target = p.id(sys.Target)
		s.Pending = p.id(sys.Pending)
		s.Note = sys.Note
		s.Issue = sys.Issue
		if !sys.Online {
			s.Mode = "off"
			s.Target = s.HostID
			s.Busy = true
			s.Note = "等待主机调度服务连接"
		}
	}
	if p.next.ID != "" {
		s.Pending = p.next.ID
	}
	if sys.Mode == "pool" && sys.Online {
		lanes := d.group.pool.describe(d.sharedLocked(), sys.Adaptive)
		// The native relay already counts the incoming client socket.
		now := time.Now().UnixMilli()
		for _, lane := range lanes {
			lane.ObservedMS = now
			s.Lanes = append(s.Lanes, lane)
		}
		// System receive counters already include incoming member traffic.
	}
	return s
}

func (d *desktopSystem) sharedLocked() []exit {
	a := d.group
	var out []exit
	sys := d.engine.state()
	gateway := gatewayReceiver(sys)
	if gateway && !d.gatewayVerifiedLocked(sys) {
		return nil
	}
	for _, e := range a.exitsLocked(false) {
		if e.peer != nil && e.available && !d.pool.mapped(e.owner) && e.owner != a.target && e.owner != a.pending {
			if gateway {
				p := a.peers[e.owner]
				if p == nil || len(p.lan) == 0 {
					continue
				}
				e.guard = lanKey(p.lan)
			}
			out = append(out, e)
		}
	}
	return out
}

func (d *desktopSystem) control(cmd command, actor string) error {
	p, a := d.pool, d.group
	p.changes.Lock()
	defer p.changes.Unlock()
	a.mu.Lock()
	m, ok := a.cfg.Members[actor]
	allowed := actor == "" || ok && m.Manage
	if !allowed || a.quitting || a.cfg.Parent != nil || p.next.ID != "" {
		a.mu.Unlock()
		return errors.New("当前设备无权切换")
	}
	active := a.mode == "pool" && (a.target != a.cfg.Local.ID || a.pending != "")
	a.mu.Unlock()
	sys := d.engine.state()
	if !sys.Online || sys.Busy || sys.Pending != "" {
		return errors.New("请等待主机就绪")
	}
	switch cmd.Op {
	case "select":
		found := false
		for _, v := range sys.Devices {
			if p.id(v.ID) == cmd.ID {
				if !v.Online || !v.Ready {
					return errors.New("设备未就绪或仅提供出口")
				}
				cmd.ID = v.ID
				found = true
				break
			}
		}
		if !found {
			a.mu.Lock()
			peer := a.peers[cmd.ID]
			valid := peer != nil && peer.ready && time.Since(peer.seen) < 10*time.Second && !peer.gateway && !p.mapped(cmd.ID)
			a.mu.Unlock()
			if !valid {
				return errors.New("设备尚未就绪")
			}
			if sys.Mode != "pool" || sys.Target != sys.HostID {
				if _, err := d.engine.ctrl(command{Op: "select", ID: sys.HostID}); err != nil {
					return err
				}
				a.mu.Lock()
				p.next, p.actor, p.until = cmd, actor, time.Now().Add(50*time.Second)
				a.mu.Unlock()
				return nil
			}
			if !p.ready(false) {
				d.renewPool()
			}
			if !p.ready(false) {
				return errors.New("主机正在连接调度服务，请稍后重试")
			}
			return a.groupControl(cmd, actor)
		}
	case "check", "policy":
		a.pool.resetWait()
		_, err := d.engine.ctrl(cmd)
		return err
	case "mode":
		if cmd.Mode == "pool" && active {
			return nil
		}
		if cmd.Mode != "pool" && cmd.Mode != "off" && cmd.Mode != "local" && cmd.Mode != "rules" {
			return errors.New("未知模式")
		}
	default:
		return errors.New("不支持此调度操作")
	}
	if active {
		if err := a.groupControl(command{Op: "mode", Mode: "off"}, actor); err != nil {
			return err
		}
		d.renewPool()
	}
	if cmd.Op == "select" && sys.Target == cmd.ID && sys.Mode == "pool" {
		return nil
	}
	_, err := d.engine.ctrl(cmd)
	return err
}

func (p *groupPool) ready(lend bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readyLocked(lend)
}

func (p *groupPool) readyLocked(lend bool) bool {
	return time.Since(p.refreshed) < 9*time.Second && (!lend || p.lending)
}
