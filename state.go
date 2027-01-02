package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
)

type event struct {
	At            time.Time
	Kind, Message string
}
type meter struct {
	In, Out atomic.Int64
	Active  atomic.Int64
}
type device struct {
	SystemDevice bool `json:",omitempty"`
	identity
	Online, Share, Controllable, Active, Ready bool
	RTT                                        int64
	Status                                     string
}
type laneView struct {
	Attempts     int64 `json:",omitempty"`
	NoReplies    int64 `json:",omitempty"`
	DialFailures int64 `json:",omitempty"`
	RetrySeconds int64 `json:",omitempty"`
	ObservedMS   int64 `json:",omitempty"`

	DNSIssue                string `json:",omitempty"`
	Mbps                    float64
	ID, Name, Owner, Status string
	Rx, Tx, Active          int64
	Available               bool
	Weight                  float64
}
type snapshot struct {
	Assist                                                                                                                 *assistView `json:",omitempty"`
	nativeAssist                                                                                                           bool
	nativeReceipt                                                                                                          bool
	nativeLoad                                                                                                             map[string]deviceReading
	nativeSkip                                                                                                             string
	nativeRev                                                                                                              uint64
	nativeFallback                                                                                                         bool
	SampleMS                                                                                                               int64 `json:",omitempty"`
	Unified                                                                                                                bool  `json:",omitempty"`
	MobileSupported, MobileOpen, MobilePaired, MobilePaused                                                                bool
	LANListen                                                                                                              string
	HasSystem, SystemView                                                                                                  bool
	Tools                                                                                                                  []string `json:",omitempty"`
	SavedListen                                                                                                            string   `json:",omitempty"`
	InvitationActive                                                                                                       *bool    `json:",omitempty"`
	InvitationUntilMS                                                                                                      int64    `json:",omitempty"`
	Solo                                                                                                                   bool
	Download                                                                                                               transferView
	Linked                                                                                                                 []device
	ControlOnly, LocalHost                                                                                                 bool
	Revision                                                                                                               uint64
	Busy                                                                                                                   bool
	Backends                                                                                                               []string
	DownMbps, UpMbps                                                                                                       float64
	Version, LocalID, HostID, Name, Profile, Mode, Target, Pending, Policy, Proxy, Listen, Backend, Note, Issue, RouterURL string
	Started                                                                                                                time.Time
	Online, Manage, Share, Enabled, Adaptive                                                                               bool
	Devices                                                                                                                []device
	Lanes                                                                                                                  []laneView
	Events                                                                                                                 []event
	Interfaces                                                                                                             []networkCard
	Extra, Domains                                                                                                         []string
	Rx, Tx, Connections                                                                                                    int64
	Bridge                                                                                                                 bridgeView
}
type command struct {
	onlyIdle                                                         bool
	expect                                                           *selection
	Op, Name, Address, Invite, ID, Mode, Backend, RouterURL, Profile string
	Mobile, LocalNetwork, Allow, Share, Adaptive, Manage             bool
	Domains, Extra                                                   []string
}
type peer struct {
	usage                        deviceReading
	lease, releasing, gateway    bool
	lan                          []string
	directLAN                    string
	receiver                     *laneView
	skipAck                      string
	id                           identity
	session                      *yamux.Session
	share, manage, ready, active bool
	seen                         time.Time
	rtt                          int64
	state                        string
}
type invitation struct {
	Address string
	Digest  string
	Expiry  time.Time
	Manage  bool
}
type controller struct {
	assistGate                                     sync.Mutex
	assist                                         assistControl
	assistChanging                                 atomic.Bool
	assistAwaiting                                 atomic.Bool
	openFlows                                      atomic.Int64
	localUsage                                     deviceReading
	forwarded                                      atomic.Uint64
	recentWeb                                      atomic.Int64
	receiverLocal                                  metric
	receiverTurn                                   uint64
	receiverHolds                                  receiverHolds
	usageEpoch                                     uint64
	traces                                         *traceStore
	traceHost                                      *desktopSystem
	mobile                                         mobileService
	mobileDial                                     func(context.Context, string, *tls.Config) (net.Conn, error)
	lan                                            net.Listener
	lanBind                                        lanEndpoint
	desktop                                        *desktopSystem
	inputWake                                      chan struct{}
	memberWant, changing, restorePending, quitting bool
	gatewaySkip                                    []string
	usageSkip                                      []string
	gatewayAck                                     string
	forward, sharing                               flowScope
	download                                       transferManager
	solo                                           bool
	beacon                                         *net.UDPConn
	ctx                                            context.Context
	cancel                                         context.CancelFunc
	dir                                            string
	mu                                             sync.Mutex
	changes                                        sync.Mutex
	cfg                                            config
	proxy                                          string
	mode, target, pending                          string
	until                                          time.Time
	started                                        time.Time
	log                                            []event
	note                                           string
	invitation                                     invitation
	hub                                            net.Listener
	peers                                          map[string]*peer
	parent                                         *peer
	parentStatus                                   snapshot
	parentSeen                                     time.Time
	applied                                        bool
	issue                                          string
	network                                        input
	wake                                           chan struct{}
	pool                                           *scheduler
	load                                           *meter
	slots                                          chan struct{}
	stopOnce                                       sync.Once
	bridge                                         bridgeView
	revision                                       uint64
	legacy                                         *classicClient
	dial                                           func(context.Context, string, string) (net.Conn, error)
}

func newController(dir string, c config) *controller {
	ctx, cancel := context.WithCancel(context.Background())
	a := &controller{ctx: ctx, cancel: cancel, dir: dir, cfg: c, mode: "off", target: c.Local.ID, started: time.Now(), peers: make(map[string]*peer), wake: make(chan struct{}, 1), slots: make(chan struct{}, maxStreams), pool: newScheduler(), load: &meter{}, dial: dialWeb}
	a.traces = &traceStore{}
	a.mobile.start = startMobileEntry
	a.network = plainInput{}
	a.inputWake = make(chan struct{}, 1)
	a.forward.reset(ctx)
	a.sharing.reset(ctx)
	return a
}
func (a *controller) updateLocked(c config) error {
	if err := saveConfig(a.dir, c); err != nil {
		return errors.New("无法写入配置，原设置已保留")
	}
	a.cfg = c
	return nil
}
func (a *controller) eventLocked(kind, content string) {
	e := event{time.Now(), kind, content}
	a.log = append([]event{e}, a.log...)
	if len(a.log) > 200 {
		a.log = a.log[:200]
	}
}
func (a *controller) notify() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
func (a *controller) run() error {
	if a.solo {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.legacy != nil {
		go a.watchClassic()
	}
	if a.cfg.Listen != "" && a.cfg.Parent == nil {
		if err := a.listenLocked(a.cfg.Listen); err != nil {
			a.eventLocked("异常", "上次使用的地址暂不可用，请在设备配对页重新选择网卡。")
		}
	}
	a.eventLocked("启动", "控制台已启动，保留原网络。")
	if a.unifiedHost() {
		a.desktop.startPool()
	}
	go a.inputWorker()
	go a.watch()
	if a.legacy == nil {
		go a.watchAssist()
	}
	return nil
}
func (a *controller) close() {
	a.stopOnce.Do(func() {
		a.cancel()
		select {
		case <-a.download.cancelJob():
		case <-time.After(5 * time.Second):
		}
		a.mu.Lock()
		a.stopMobileLocked()
		a.closeLANLocked()
		if a.beacon != nil {
			a.beacon.Close()
			a.beacon = nil
		}
		if a.hub != nil {
			a.hub.Close()
		}
		if a.parent != nil {
			a.parent.session.Close()
		}
		for _, p := range a.peers {
			p.session.Close()
		}
		a.mu.Unlock()
		a.changes.Lock()
		defer a.changes.Unlock()
		if a.network != nil {
			for attempt := 0; attempt < 3; attempt++ {
				if err := a.network.stop(); err == nil {
					break
				} else if attempt == 2 {
					fmt.Fprintln(os.Stderr, "LinkFlow: 临时规则未能恢复。请在原配置目录重新启动，或在接入程序中重新应用原配置。")
					break
				}
				time.Sleep(350 * time.Millisecond)
			}
		}
	})
}
func (a *controller) state() snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snapshotLocked()
}
func opName(mode string) string {
	switch mode {
	case "pool":
		return "多路加速"
	case "local":
		return "本地线路"
	case "rules":
		return "域名分流"
	}
	return "原网络"
}
func (a *controller) snapshotLocked() snapshot {
	c := a.cfg
	var s snapshot
	if a.legacy != nil {
		s = a.parentStatus
		s.ControlOnly = true
		s.Linked = []device{}
		for _, id := range sortedIDs(c.Members) {
			v := device{identity: c.Members[id].Identity}
			if p := a.peers[id]; p != nil {
				v.identity = p.id
				v.Online = time.Since(p.seen) < 12*time.Second
			}
			s.Linked = append(s.Linked, v)
		}
		s.LocalHost = true
		if a.hub != nil {
			s.Listen = a.hub.Addr().String()
		}
		s.Profile = "classic"
		s.Bridge = a.bridge
		s.Version = version
		s.LocalID = c.Local.ID
		if a.legacy.localID != "" {
			s.LocalID = a.legacy.localID
		}
		s.Name = c.Local.Name
		s.RouterURL = c.RouterURL
		s.Backend = "classic"
		if s.Started.IsZero() {
			s.Started = a.started
		}
		return s
	}
	if c.Parent != nil {
		s = a.parentStatus
		s.Profile = "member"
		if !s.ControlOnly {
			s.HostID = c.Parent.ID
		}
		connected := a.parent != nil && time.Since(a.parentSeen) < 12*time.Second
		s.Online = connected && (!s.ControlOnly || s.Online)
		s.Manage = c.Parent.Manage && s.Online
		if !s.Online {
			s.Mode = "off"
			s.Target = ""
			s.Pending = ""
			if s.Unified && len(s.Devices) > 0 {
				// Keep the last authenticated roster visible during a transient outage,
				// without displaying stale capabilities or an active target.
				s.Devices = append([]device(nil), s.Devices...)
				for i := range s.Devices {
					v := &s.Devices[i]
					v.Active, v.Ready, v.Share = false, false, false
					v.Online = v.ID == c.Local.ID
					v.Status = "等待主机"
					if v.Online {
						v.Share = c.Share
						v.Status = ""
					}
				}
				s.Busy = false
			} else {
				s.Devices = []device{{identity: c.Local, Online: true, Ready: a.issue == "", Share: c.Share}, {identity: identity{ID: c.Parent.ID, Name: c.Parent.Host, Platform: ""}, Status: "等待主机"}}
			}
			s.Lanes = []laneView{}
			s.Events = append([]event{}, a.log...)
			s.Note = "正在重新连接主机，目前使用本机原网络。"
			if s.ControlOnly && connected {
				s.Note = "已连接控制端，等待旧版主机恢复。"
			}
			s.SampleMS = 0
			s.Rx = 0
			s.Tx = 0
			s.Connections = 0
		}
	} else {
		s = snapshot{Profile: "host", SampleMS: time.Now().UnixMilli(), Mode: a.mode, Target: a.target, Pending: a.pending, HostID: c.Local.ID, Manage: true, Online: true, Adaptive: c.Adaptive,
			Extra: append([]string{}, c.Extra...), Domains: append([]string{}, c.Domains...), Events: append([]event{}, a.log...), Note: a.note, Started: a.started}
		if a.hub != nil {
			s.Listen = a.hub.Addr().String()
		}
		localSelected := a.mode != "off" && a.target == c.Local.ID && a.pending == ""
		s.Busy = a.restorePending || localSelected && !a.applied || !localSelected && a.applied
		s.Devices = []device{{identity: c.Local, Online: true, Share: true, Controllable: true, Ready: a.issue == "", Active: localSelected && a.applied}}
		for _, id := range sortedIDs(c.Members) {
			m := c.Members[id]
			d := device{identity: m.Identity, Controllable: m.Manage}
			if p := a.peers[id]; p != nil && time.Since(p.seen) < 12*time.Second {
				d.identity = p.id
				d.Online = true
				d.Ready = p.ready
				d.Share = p.share
				d.Status = p.state
				d.Active = a.mode != "off" && a.target == id && a.pending == "" && p.active && p.ready
				if p.lease && a.pending != id && a.target != id {
					s.Busy = true
					d.Status = "正在恢复网络"
				}
				d.RTT = p.rtt
			}
			s.Devices = append(s.Devices, d)
			s.Linked = append(s.Linked, d)
		}
		s.Lanes = a.pool.describe(a.exitsLocked(true), c.Adaptive)
		s.Rx = a.load.In.Load()
		s.Tx = a.load.Out.Load()
		s.Connections = a.load.Active.Load()
		s.Revision = a.revision
		s.LocalHost = true
	}
	if s.Started.IsZero() {
		s.Started = a.started
	}
	s.Version = version
	s.LocalID = c.Local.ID
	s.Name = c.Local.Name
	s.Share = c.Share
	s.Backend = c.Backend
	if s.ControlOnly {
		s.Backend = "classic"
	}
	s.Proxy = a.proxy
	s.Enabled = a.applied && s.Online && s.Mode != "off" && s.Target == c.Local.ID && s.Pending == ""
	s.RouterURL = c.RouterURL
	if !s.ControlOnly || a.issue != "" {
		s.Issue = a.issue
	}
	s.Bridge = a.bridge
	if a.unifiedHost() {
		s = a.desktop.combine(s, a.desktop.engine.state())
	}
	if s.Unified && s.Online {
		for _, v := range s.Devices {
			if v.ID == s.LocalID && v.SystemDevice {
				s.Enabled = v.Active && s.Pending == "" && s.Target == s.LocalID && s.Mode != "off"
				break
			}
		}
	}
	if c.Parent == nil && !a.solo {
		s.Assist = a.assistViewLocked(s)
	}
	if s.Adaptive {
		s.Policy = "自适应"
	} else {
		s.Policy = "轮询"
	}
	if s.Events == nil {
		s.Events = []event{}
	}
	if s.Domains == nil {
		s.Domains = []string{}
	}
	if s.Extra == nil {
		s.Extra = []string{}
	}
	return s
}
func sortedIDs(m map[string]member) []string {
	ids := make([]string, 0, len(m))
	for k := range m {
		ids = append(ids, k)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
func (a *controller) ctrl(cmd command) (string, error) {
	if cmd.Op == "browser-install" || cmd.Op == "browser-remove" {
		return a.browserSetup(cmd.Name, cmd.Op == "browser-remove")
	}
	if cmd.Op == "download-browser" {
		return "", a.startBrowser()
	}
	if a.solo {
		return "", errors.New("独立下载窗口不支持设备操作")
	}
	if cmd.Op == "cancel-invite" {
		a.mu.Lock()
		a.invitation = invitation{}
		a.syncLANLocked()
		a.maintainMobileLocked()
		a.mu.Unlock()
		return "", nil
	}
	if cmd.Op == "mobile-pause" {
		return "", a.pauseMobile(!cmd.Allow)
	}
	if cmd.Op == "rebind-host" {
		return "", a.rebindHost(cmd.Address)
	}
	if a.legacy != nil && cmd.Op != "router" && cmd.Op != "name" && cmd.Op != "forget" && cmd.Op != "stop-sharing" && cmd.Op != "invite" {
		err := a.legacy.command(a.ctx, cmd)
		a.notify()
		return "", err
	}
	switch cmd.Op {
	case "invite":
		return a.invite(cmd)
	case "join":
		if a.unifiedHost() {
			return "", errors.New("本机已是统一设备组主机")
		}
		return "", a.join(cmd)
	case "leave":
		return "", a.leave()
	case "forget":
		return "", a.forget(cmd.ID)
	case "stop-sharing":
		if a.unifiedHost() {
			return "", errors.New("请在设备组中撤销邀请或移除成员")
		}
		return "", a.stopHost()
	case "name", "share", "backend", "interfaces", "router":
		return "", a.settings(cmd)
	case "select", "mode", "policy", "domains", "check", "assist":
		a.mu.Lock()
		joined := a.cfg.Parent != nil
		p := a.parent
		allowed := joined && a.cfg.Parent.Manage
		a.mu.Unlock()
		if joined {
			if p == nil || !allowed {
				return "", errors.New("只有已获控制权限的在线设备能操作主机")
			}
			r, err := request(p.session, wire{Kind: "control", Cmd: &cmd})
			if err != nil {
				return "", errors.New("主机暂不可用")
			}
			if !r.OK {
				return "", errors.New(r.Error)
			}
			a.notify()
			return "", nil
		}
		return "", a.controlHost(cmd, "")
	default:
		return "", errors.New("不支持的操作")
	}
}
func (a *controller) controlHost(cmd command, actor string) error {
	if cmd.Op == "assist" || cmd.Op == "select" || cmd.Op == "mode" {
		a.assistGate.Lock()
		defer a.assistGate.Unlock()
		if cmd.Op == "assist" {
			return a.setAssist(cmd.Mode, actor)
		}
		if err := a.routeControl(cmd, actor); err != nil {
			return err
		}
		a.mu.Lock()
		a.disableAssistLocked("已按手动选择退出空闲互助")
		a.mu.Unlock()
		return nil
	}
	return a.routeControl(cmd, actor)
}

func (a *controller) routeControl(cmd command, actor string) error {
	if a.unifiedHost() {
		return a.desktop.control(cmd, actor)
	}
	return a.groupControl(cmd, actor)
}
func (a *controller) groupControl(cmd command, actor string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent != nil {
		return errors.New("当前设备已加入其他主机")
	}
	if cmd.expect != nil && (*cmd.expect != (selection{a.target, a.mode, a.revision}) || a.pending != "") {
		return errors.New("加速设置已变化")
	}
	if cmd.onlyIdle && (!a.assist.enabled || !a.mayAssistLocked(a.assist.actor) || !a.assistChanging.Load() || a.openFlows.Load() != 0 || a.filesBusy() || a.pending != "" || a.changing || a.restorePending) {
		return errAssistBusy
	}
	if actor != "" {
		m, ok := a.cfg.Members[actor]
		if !ok || !m.Manage {
			return errors.New("此设备没有控制权限")
		}
	}
	c := a.cfg.copy()
	previousTarget, previousMode, previousPending := a.target, a.mode, a.pending
	if a.quitting {
		return errors.New("主机正在退出")
	}
	switch cmd.Op {
	case "select":
		if cmd.ID == c.Local.ID {
			if a.issue != "" {
				return errors.New("请先解决本机接入问题")
			}
			a.target = c.Local.ID
			a.pending = ""
			a.mode = "pool"
			a.note = ""
			a.eventLocked("设备", "已请求切换到 "+c.Local.Name)
		} else {
			p := a.peers[cmd.ID]
			if p == nil || time.Since(p.seen) > 10*time.Second || !p.ready {
				return errors.New("目标设备未就绪，请检查它是否在线")
			}
			if a.target == cmd.ID && p.active && a.mode == "pool" {
				return nil
			}
			a.pending = cmd.ID
			a.target = c.Local.ID
			a.until = time.Now().Add(55 * time.Second)
			a.mode = "pool"
			a.note = "正在等待 " + p.id.Name + " 确认接入。"
			a.eventLocked("设备", "请求切换到 "+p.id.Name)
		}
	case "mode":
		switch cmd.Mode {
		case "pool", "local", "rules", "off":
		default:
			return errors.New("未知网络模式")
		}
		if cmd.Mode == "rules" && len(c.Domains) == 0 {
			return errors.New("请先设置至少一个分流域名")
		}
		if cmd.Mode != "pool" {
			a.pending = ""
			a.target = c.Local.ID
		}
		a.mode = cmd.Mode
		a.note = ""
		a.eventLocked("模式", "已选择"+opName(a.mode))
	case "policy":
		c.Adaptive = cmd.Adaptive
		if err := a.updateLocked(c); err != nil {
			return err
		}
		a.eventLocked("调度", map[bool]string{true: "已启用自适应调度", false: "已启用轮询调度"}[c.Adaptive])
	case "domains":
		names, err := normalizeDomains(cmd.Domains)
		if err != nil {
			return err
		}
		c.Domains = names
		if len(names) == 0 && a.mode == "rules" {
			return errors.New("域名分流启用期间，名单不能为空")
		}
		if err = a.updateLocked(c); err != nil {
			return err
		}
		a.eventLocked("分流", fmt.Sprintf("已保存 %d 个分流域名", len(names)))
	case "check":
		a.pool.resetWait()
		a.eventLocked("诊断", "已请求检查已配对设备和本地出口。")
		go a.checkLinks()
	default:
		return errors.New("操作不在允许范围内")
	}
	if cmd.Op == "mode" || cmd.Op == "select" {
		a.revision++
		if previousTarget != a.target || previousMode != a.mode || previousPending != a.pending {
			a.detachFlowsLocked()
		}
	}
	a.notify()
	return nil
}
func (a *controller) settings(cmd command) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.cfg.copy()
	note := ""
	switch cmd.Op {
	case "name":
		if !cleanName(cmd.Name) {
			return errors.New("设备名最长 30 个字，支持中英文、数字、空格和常用连接符")
		}
		c.Local.Name = cmd.Name
		note = "已更新本机名称"
	case "share":
		c.Share = cmd.Share
		note = map[bool]string{true: "已允许向配对组提供本机出口", false: "已停止分配本机出口"}[c.Share]
	case "interfaces":
		if a.unifiedHost() {
			return errors.New("网卡由系统调度服务管理")
		}
		if c.Parent != nil {
			return errors.New("请在主机上设置额外网卡")
		}
		if len(cmd.Extra) > 4 {
			return errors.New("最多使用四个指定网卡地址")
		}
		seen := map[string]bool{}
		for _, ip := range cmd.Extra {
			if !ownIP(ip) || ip == "127.0.0.1" || seen[ip] {
				return errors.New("网卡地址重复或不可用")
			}
			seen[ip] = true
		}
		c.Extra = append([]string{}, cmd.Extra...)
		note = "已更新主机出口"
	case "backend":
		if a.unifiedHost() {
			return errors.New("接入方式由系统调度服务管理")
		}
		if a.applied || a.pending != "" || a.changing || a.restorePending {
			return errors.New("请先恢复原网络，再更改接入方式")
		}
		if cmd.Backend != "manual" && cmd.Backend != "clash" && cmd.Backend != "router" {
			return errors.New("不支持的接入方式")
		}
		if !inputSupported(cmd.Backend) {
			return errors.New("当前系统没有对应的接入组件")
		}
		c.Backend = cmd.Backend
		note = "已更新接入方式。切换到此设备后生效。"
	case "router":
		if cmd.RouterURL != "" && !validRouterURL(cmd.RouterURL) {
			return errors.New("请输入局域网中明确的路由器 IPv4 管理地址")
		}
		c.RouterURL = cmd.RouterURL
		note = "已保存本机的路由器管理入口"
	}
	if err := a.updateLocked(c); err != nil {
		return err
	}
	if cmd.Op == "backend" {
		a.issue = ""
	}
	if cmd.Op == "share" && !c.Share {
		a.sharing.reset(a.ctx)
	}
	a.eventLocked("设置", note)
	a.notify()
	return nil
}
func (a *controller) fallbackLocked(message string) {
	a.revision++
	a.detachFlowsLocked()
	a.mode = "off"
	a.target = a.cfg.Local.ID
	a.pending = ""
	a.note = message
	if message != "" {
		a.eventLocked("异常", message)
	}
}
func (a *controller) forget(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	m, ok := a.cfg.Members[id]
	if !ok {
		return errors.New("设备不存在")
	}
	c := a.cfg.copy()
	delete(c.Members, id)
	if err := a.updateLocked(c); err != nil {
		return err
	}
	a.syncLANLocked()
	a.maintainMobileLocked()
	if p := a.peers[id]; p != nil {
		delete(a.peers, id)
		go p.session.Close()
	}
	if a.target == id || a.pending == id {
		a.receiverLostLocked(id, "设备已移除")
	}
	a.eventLocked("设备", "已撤销 "+m.Identity.Name+" 的配对")
	a.notify()
	return nil
}
func equalKey(x, y string) bool {
	return len(x) == 64 && subtle.ConstantTimeCompare([]byte(x), []byte(y)) == 1
}
func (a *controller) eventsCSV() []byte {
	return exportCSV(a.state().Events)
}
func resetOwnedFile(dir string) { _ = os.Remove(filepath.Join(dir, "runtime.json")) }
