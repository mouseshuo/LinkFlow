package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Only this view may reach the web UI. No UID or broker credentials.
type bridgeView struct {
	Enabled, Connected, Active bool
	Topic, Target, State, Last string
}
type switchOptions struct {
	Enabled                    bool
	Broker, Topic, Target, UID string
}

var switchTopic = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9]{0,48}006$")
var userID = regexp.MustCompile("^[a-zA-Z0-9_-]{16,128}$")

func readSwitch(filename string) (switchOptions, error) {
	if filename == "" {
		return switchOptions{}, nil
	}
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return switchOptions{}, errors.New("开关配置必须是仅当前用户可读的小型本地文件")
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		return switchOptions{}, errors.New("无法读取开关配置")
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})))
	var opt switchOptions
	// A duplicate Enabled field must not silently override an explicit opt-out.
	invalid := errors.New("开关配置格式无效")
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return switchOptions{}, invalid
	}
	fields := map[string]any{"enabled": &opt.Enabled, "broker": &opt.Broker, "topic": &opt.Topic, "target": &opt.Target, "uid": &opt.UID}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		name = strings.ToLower(name)
		dst := fields[name]
		if err != nil || !ok || dst == nil {
			return switchOptions{}, invalid
		}
		value, err := dec.Token()
		if err != nil {
			return switchOptions{}, invalid
		}
		switch p := dst.(type) {
		case *string:
			*p, ok = value.(string)
		case *bool:
			*p, ok = value.(bool)
		}
		if !ok {
			return switchOptions{}, invalid
		}
		delete(fields, name)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || dec.Decode(&struct{}{}) != io.EOF {
		return switchOptions{}, invalid
	}
	if !opt.Enabled {
		return switchOptions{}, nil
	}
	opt.Broker = strings.ToLower(opt.Broker)
	if !strings.HasSuffix(opt.Broker, ".bemfa.com") || !validHost(opt.Broker) || !switchTopic.MatchString(opt.Topic) || !classicID.MatchString(opt.Target) {
		return switchOptions{}, errors.New("请检查巴法云域名、以 006 结尾的开关主题和目标设备 ID")
	}
	if opt.UID == "" {
		opt.UID = os.Getenv("LINKFLOW_BEMFA_UID")
	}
	if !userID.MatchString(opt.UID) {
		return switchOptions{}, errors.New("请在私有配置中设置 UID，或使用环境变量 LINKFLOW_BEMFA_UID")
	}
	return opt, nil
}

type selection struct {
	target, mode string
	revision     uint64
}

func selected(s snapshot) selection { return selection{s.Target, s.Mode, s.Revision} }
func (s selection) command() command {
	if s.mode == "pool" {
		return command{Op: "select", ID: s.target}
	}
	return command{Op: "mode", Mode: s.mode}
}

type linkSwitch struct {
	target          string
	previous, owned *selection
	deferredOff     bool
	send            func(command) error
}

func ready(s snapshot, id string) bool {
	for _, v := range s.Devices {
		if v.ID == id && v.Online && v.Ready {
			return true
		}
	}
	return false
}
func (b *linkSwitch) actual(s snapshot) bool {
	if !s.Online || s.Busy || s.Mode != "pool" || s.Pending != "" || s.Target != b.target {
		return false
	}
	// For the host, device.Active reflects selection before input setup finishes.
	if s.Profile == "host" && s.Target == s.LocalID && !s.Enabled {
		return false
	}
	for _, v := range s.Devices {
		if v.ID == b.target && v.Online && v.Ready && v.Active {
			return true
		}
	}
	return false
}

// Reconcile once per observation. OFF is allowed only for a change owned by
// this session. A manual switch, disconnect or restart cancels ownership.
func (b *linkSwitch) apply(s snapshot, op string) string {
	if !s.Online || !s.Manage || b.owned != nil && !ready(s, b.target) {
		b.previous = nil
		b.owned = nil
		b.deferredOff = false
	}
	if !s.Online || !s.Manage {
		if op != "" {
			return "主机离线，已忽略指令"
		}
		return ""
	}
	if op == "on" {
		b.deferredOff = false
	}
	if s.Busy || s.Pending != "" {
		if op == "off" && b.owned != nil {
			b.deferredOff = true
			return "等待切换完成后恢复"
		}
		if op != "" {
			return "设备正在切换，已忽略重复指令"
		}
		return ""
	}
	current := selected(s)
	if b.owned != nil && *b.owned != current {
		b.previous = nil
		b.owned = nil
		b.deferredOff = false
	}
	if op == "" && b.deferredOff {
		op = "off"
	}
	switch op {
	case "on":
		if current.mode == "pool" && current.target == b.target {
			return "当前已选中目标"
		}
		if !ready(s, b.target) {
			return "目标设备未就绪"
		}
		if b.send(command{Op: "select", ID: b.target, expect: &current}) != nil {
			return "切换未获确认，已保留原设置"
		}
		next := current.revision + 1
		if s.Profile == "classic" {
			next = 0
		}
		b.previous = &current
		b.owned = &selection{b.target, "pool", next}
		return "开关已请求加速"
	case "off":
		b.deferredOff = false
		if b.owned == nil || b.previous == nil {
			return "未接管当前选择，保持现状"
		}
		old := *b.previous
		restore := old.command()
		restore.expect = &current
		if old.mode == "pool" && !ready(s, old.target) {
			return "原设备离线，请手动选择"
		}
		if b.send(restore) != nil {
			return "未能恢复，保留当前选择"
		}
		b.previous = nil
		b.owned = nil
		return "已请求恢复之前的选择"
	}
	return ""
}

func mqttCommand(msg mqtt.Message, topic string) string {
	if msg.Retained() || msg.Duplicate() || msg.Topic() != topic || len(msg.Payload()) > 3 {
		return ""
	}
	switch string(msg.Payload()) {
	case "on":
		return "on"
	case "off":
		return "off"
	}
	return ""
}
func connectionOptions(o switchOptions) *mqtt.ClientOptions {
	opts := mqtt.NewClientOptions().AddBroker("ssl://" + o.Broker + ":9503").SetClientID(o.UID).
		SetTLSConfig(&tls.Config{ServerName: o.Broker, MinVersion: tls.VersionTLS12}).
		SetProtocolVersion(4).SetCleanSession(true).SetAutoReconnect(false).
		SetConnectRetry(false).SetConnectTimeout(7 * time.Second).SetKeepAlive(40 * time.Second).
		SetWriteTimeout(5 * time.Second).SetPingTimeout(5 * time.Second)
	return opts
}
func waitMQTT(ctx context.Context, token mqtt.Token) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(10 * time.Second):
		return false
	case <-token.Done():
		return token.Error() == nil
	}
}
func (a *controller) switchState(online bool, state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.bridge.Connected = online
	a.bridge.State = state
}
func (a *controller) startSwitch(o switchOptions) error {
	if !o.Enabled {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Parent != nil {
		return errors.New("请在主机或旧版已配对的控制端启用开关")
	}
	if a.legacy == nil {
		if _, ok := a.cfg.Members[o.Target]; !ok && o.Target != a.cfg.Local.ID {
			return errors.New("开关只能选择已经配对的设备")
		}
	}
	a.bridge = bridgeView{Enabled: true, Topic: o.Topic, Target: o.Target, State: "等待连接"}
	go a.switchLoop(o)
	return nil
}
func (a *controller) switchLoop(o switchOptions) {
	b := &linkSwitch{target: o.Target, send: func(c command) error {
		_, err := a.ctrl(c)
		return err
	}}
	interval := 5 * time.Second
	for a.ctx.Err() == nil {
		a.switchState(false, "正在连接")
		ok := a.switchSession(o, b, connectionOptions(o))
		a.switchState(false, "连接中断，稍后重试")
		if ok {
			interval = 5 * time.Second
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(interval):
		}
		interval = min(time.Minute, interval*2)
	}
}
func (a *controller) switchSession(o switchOptions, b *linkSwitch, opts *mqtt.ClientOptions) bool {
	lost := make(chan struct{}, 1)
	cmds := make(chan string, 4)
	opts.SetConnectionLostHandler(func(_ mqtt.Client, _ error) {
		select {
		case lost <- struct{}{}:
		default:
		}
	})
	client := mqtt.NewClient(opts)
	defer client.Disconnect(150)
	if !waitMQTT(a.ctx, client.Connect()) {
		return false
	}
	token := client.Subscribe(o.Topic, 0, func(_ mqtt.Client, m mqtt.Message) {
		if op := mqttCommand(m, o.Topic); op != "" {
			select {
			case cmds <- op:
			default:
			}
		}
	})
	if !waitMQTT(a.ctx, token) {
		return false
	}
	// Paho completes the token even when the broker refuses the subscription.
	sub, ok := token.(*mqtt.SubscribeToken)
	if !ok {
		return false
	}
	if qos, granted := sub.Result()[o.Topic]; !granted || qos != 0 {
		return false
	}
	a.switchState(true, "已连接")
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := ""
	for a.ctx.Err() == nil {
		op := ""
		select {
		case <-a.ctx.Done():
			return true
		case <-lost:
			return true
		case op = <-cmds:
		case <-tick.C:
		}
		s := a.state()
		// Read fresh classic state after a request to avoid treating delayed
		// acknowledgements as manual changes in the local dashboard cache.
		if a.legacy != nil && (op != "" || b.owned != nil && selected(s) != *b.owned && s.Pending == "") {
			var err error
			s, err = a.legacy.status(a.ctx)
			if err != nil {
				continue
			}
		}
		message := b.apply(s, op)
		active := b.actual(s)
		a.mu.Lock()
		if message != "" {
			a.bridge.Last = message
			a.eventLocked("联动", message)
		}
		a.bridge.Active = active
		a.mu.Unlock()
		if op != "" || message != "" {
			last = ""
			continue
		}
		if !s.Online || s.Pending != "" || s.Busy {
			continue
		}
		actual := "off"
		if active {
			actual = "on"
		}
		if actual != last {
			if !waitMQTT(a.ctx, client.Publish(o.Topic+"/up", 0, false, actual)) {
				return true
			}
			last = actual
		}
	}
	return true
}
