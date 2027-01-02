package main

// This adapter only talks to a previously paired LinkFlow 3.0 console.
// Pairing files and the address stay local. No command string from a broker
// or browser is ever forwarded to the older controller.
import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type classicClient struct {
	binding            string
	aliases            map[string]string
	localID            string
	address, key, host string
	tls                *tls.Config
	changes            sync.Mutex
}
type classicDashboard struct {
	ExitReceiptVersion             int
	AssistVersion                  int
	AssistRevision                 uint64
	AssistFallbackRevision         uint64
	GatewayAck                     string
	Extra                          []string
	Version, ModeValue             int
	Connections, Received, Elapsed int64
	Down, Up, Total                float64
	SourceTicks                    int64
	Adaptive, Busy, Online         bool
	Target, Pending, Note, Failure string
	Lanes                          []struct {
		Key, Link      string
		Online, Usable bool
		Mbps, Weight   float64
		Bytes, Active  int64
	}
	Peers []struct {
		Key, Stage, Issue string
		Ready, Installed  bool
		Usage             *nativeUsage
	}
	Events []struct{ At, Kind, Message string }
}

var classicID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,40}$")
var hexSecret = regexp.MustCompile("^[0-9A-F]{64}$")

func newClassic(file, endpoint, host string) (*classicClient, error) {
	if !validEndpoint(endpoint) || (host != "" && !classicID.MatchString(host)) {
		return nil, errors.New("请填写旧版主机的私网地址和端口")
	}
	var cred struct{ Token, Pin, Certificate string }
	data, err := os.ReadFile(file)
	if err != nil || len(data) > 65536 || json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &cred) != nil || !hexSecret.MatchString(cred.Token) || !hexSecret.MatchString(cred.Pin) {
		return nil, errors.New("旧版控制端的配对文件不可用")
	}
	block, _ := pem.Decode([]byte(cred.Certificate))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("旧版配对文件缺少证书")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	hash := sha256.Sum256(block.Bytes)
	if err != nil || !equalKey(hex.EncodeToString(hash[:]), strings.ToLower(cred.Pin)) || cert.VerifyHostname("linkflow.home") != nil {
		return nil, errors.New("旧版控制端证书不匹配")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tc := &tls.Config{RootCAs: roots, ServerName: "linkflow.home", MinVersion: tls.VersionTLS12,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !cs.PeerCertificates[0].Equal(cert) {
				return errors.New("旧版主机证书已变化")
			}
			return nil
		}}
	return &classicClient{address: endpoint, key: cred.Token, host: host, tls: tc, binding: digest(cred.Pin + "|" + endpoint + "|" + host)}, nil
}
func (a *controller) bindClassic() error {
	c := a.cfg.copy()
	if a.legacy == nil || c.Parent != nil || len(a.legacy.binding) != 64 {
		return errors.New("旧版控制端请使用独立的数据目录")
	}
	if c.ClassicBinding != "" {
		if !equalKey(c.ClassicBinding, a.legacy.binding) {
			return errors.New("此目录已关联另一台旧版主机")
		}
		return nil
	}
	if c.Listen != "" || len(c.Members) > 0 || c.Backend != "manual" {
		return errors.New("旧版兼容模式请使用独立的空目录")
	}
	c.ClassicBinding = a.legacy.binding
	return a.updateLocked(c)
}
func (c *classicClient) exchange(ctx context.Context, operation string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	dialer := tls.Dialer{Config: c.tls}
	conn, e := dialer.DialContext(ctx, "tcp4", c.address)
	if e != nil {
		return "", errors.New("未能与旧版主机建立已配对的连接")
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	op := "state"
	if operation != "state" {
		op = "cmd|" + base64.StdEncoding.EncodeToString([]byte(operation))
	}
	if _, e = io.WriteString(conn, "LF3|console|"+c.key+"|"+op+"\n"); e != nil {
		return "", errors.New("旧版连接中断")
	}
	s, e := bufio.NewReader(io.LimitReader(conn, 512001)).ReadString('\n')
	if e != nil || len(s) > 512000 {
		return "", errors.New("旧版主机未确认请求，请检查配对与网络")
	}
	return strings.TrimSpace(strings.TrimPrefix(s, "\ufeff")), nil
}
func (c *classicClient) status(ctx context.Context) (snapshot, error) {
	raw, err := c.exchange(ctx, "state")
	if err != nil {
		return snapshot{}, err
	}
	var d classicDashboard
	if json.Unmarshal([]byte(raw), &d) != nil || d.Version != 3 || d.ModeValue < 0 || d.ModeValue > 3 || !d.Online {
		return snapshot{}, errors.New("旧版控制端状态暂不可用")
	}
	host := c.host
	if host == "" && len(d.Lanes) > 0 {
		host = d.Lanes[0].Key
	}
	if !classicID.MatchString(host) {
		return snapshot{}, errors.New("请指定旧版主机的设备 ID")
	}
	return c.dashboard(d, host), nil
}
func (c *classicClient) dashboard(d classicDashboard, host string) snapshot {
	mode := []string{"off", "pool", "local", "rules"}[d.ModeValue]
	s := snapshot{Profile: "classic", Mode: mode, Target: d.Target, Pending: d.Pending, Note: d.Note, Issue: d.Failure, HostID: host,
		Extra: d.Extra, Online: true, Manage: true, Adaptive: d.Adaptive, Busy: d.Busy, Connections: d.Connections, Rx: d.Received, DownMbps: d.Down, UpMbps: d.Up, Policy: "轮询"}
	s.nativeAssist = d.AssistVersion == 1
	s.nativeReceipt = d.ExitReceiptVersion == 1
	s.nativeRev = d.AssistRevision
	s.nativeFallback = s.nativeAssist && d.AssistRevision != 0 && d.AssistRevision == d.AssistFallbackRevision
	if s.nativeAssist {
		s.nativeSkip = d.GatewayAck
	}
	// Physical adapter counters are sampled by the service, independently
	// of the two-second console poll and the member heartbeat.
	if d.SourceTicks > 0 {
		s.SampleMS = d.SourceTicks / 10000
		s.DownMbps = d.Total
	}
	if d.Adaptive {
		s.Policy = "自适应"
	}
	if d.Elapsed > 0 && d.Elapsed < 86400*365 {
		s.Started = time.Now().Add(-time.Duration(d.Elapsed) * time.Second)
	}
	s.Devices = []device{{identity: identity{host, strings.ToUpper(host), "Windows"}, Ready: true, Online: true, Share: true, Active: s.Target == host && s.Mode != "off", Controllable: true}}
	for _, p := range d.Peers {
		if !classicID.MatchString(p.Key) || p.Key == host {
			continue
		}
		if s.nativeAssist && p.Usage != nil {
			if reading, ok := p.Usage.reading(time.Now()); ok {
				if s.nativeLoad == nil {
					s.nativeLoad = make(map[string]deviceReading)
				}
				s.nativeLoad[p.Key] = reading
			}
		}
		platform := map[string]string{"router": "OpenWrt", "mac": "macOS", "pad": "Android"}[p.Key]
		if platform == "" {
			platform = "Windows"
		}
		s.Devices = append(s.Devices, device{identity: identity{p.Key, strings.ToUpper(p.Key), platform}, Online: p.Ready || p.Stage == "on" || p.Stage == "standby", Ready: p.Ready, Active: p.Key == d.Target && mode == "pool", Status: p.Issue})
	}
	for _, l := range d.Lanes {
		name := c.aliases[l.Key]
		if name == "" {
			name = l.Link
		}
		if name == "" {
			name = l.Key
		}
		state := "未连接"
		if l.Usable {
			state = "可用"
		} else if l.Online {
			state = "待命"
		}
		index := -1
		for i, v := range s.Devices {
			if v.ID == l.Key {
				index = i
				break
			}
		}
		if index < 0 && classicID.MatchString(l.Key) {
			// Some nodes supply a network exit but cannot be selected as targets.
			platform := map[string]string{"pad": "Android", "router": "OpenWrt", "mac": "macOS"}[l.Key]
			if platform == "" {
				platform = "Windows"
			}
			index = len(s.Devices)
			s.Devices = append(s.Devices, device{identity: identity{l.Key, name, platform}})
		}
		if index >= 0 {
			node := &s.Devices[index]
			node.Online = node.Online || l.Online || l.Usable
			node.Share = l.Usable
		}
		s.Lanes = append(s.Lanes, laneView{ID: l.Key, Owner: l.Key, Name: name, Available: l.Usable, Status: state, Rx: l.Bytes, Active: l.Active, Weight: l.Weight, Mbps: l.Mbps})
	}
	for i := range s.Devices {
		if alias := c.aliases[s.Devices[i].ID]; alias != "" {
			s.Devices[i].Name = alias
		}
	}
	for _, e := range d.Events {
		when, err := time.ParseInLocation("2006-01-02 15:04:05", e.At, time.Local)
		if err != nil {
			when, _ = time.ParseInLocation("15:04:05", e.At, time.Local)
			now := time.Now()
			when = time.Date(now.Year(), now.Month(), now.Day(), when.Hour(), when.Minute(), when.Second(), 0, time.Local)
		}
		s.Events = append(s.Events, event{when, e.Kind, e.Message})
	}
	return s
}
func classicOperation(s snapshot, cmd command) (string, error) {
	if s.Busy || s.Pending != "" || !s.Online || cmd.expect != nil && *cmd.expect != selected(s) {
		return "", errors.New("主机正在切换或设置已变化")
	}
	switch cmd.Op {
	case "mode":
		if v := map[string]string{"pool": "turbo", "local": "dual", "rules": "split", "off": "off"}[cmd.Mode]; v != "" {
			return v, nil
		}
	case "policy":
		if cmd.Adaptive == s.Adaptive {
			return "", nil
		}
		return "sched", nil
	case "check":
		return "check", nil
	case "select":
		for _, d := range s.Devices {
			if d.ID == cmd.ID && classicID.MatchString(d.ID) && d.Online && d.Ready {
				return "target:" + d.ID, nil
			}
		}
	}
	return "", errors.New("所选操作或设备目前不可用")
}
func (c *classicClient) command(ctx context.Context, cmd command) error {
	c.changes.Lock()
	defer c.changes.Unlock()
	s, err := c.status(ctx)
	if err != nil {
		return err
	}
	op, err := classicOperation(s, cmd)
	if err != nil || op == "" {
		return err
	}
	r, err := c.exchange(ctx, op)
	if err != nil {
		return err
	}
	if r != "ok" {
		return errors.New("旧版主机正在执行其他操作，稍后重试")
	}
	return nil
}
func (a *controller) watchClassic() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		s, err := a.legacy.status(a.ctx)
		a.mu.Lock()
		if err != nil {
			s = snapshot{Mode: "off", Issue: err.Error()}
		}
		a.parentStatus = s
		a.mu.Unlock()
		select {
		case <-a.ctx.Done():
			return
		case <-tick.C:
		case <-a.wake:
		}
	}
}
