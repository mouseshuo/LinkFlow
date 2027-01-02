package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Optional, machine-local binding. Its credentials and control surface are
// never part of the QR group's peer snapshots or available to its members.
type desktopSystem struct {
	pool   *groupPool
	engine *controller
	group  *controller
	unlock func()
}

type desktopBinding struct {
	GroupHost                                   string
	GroupMembers                                map[string]string
	Address, Host, Local, Name, Pairing, Switch string
	Names                                       map[string]string
}

func openDesktop(group *controller) (*desktopSystem, error) {
	dir := filepath.Join(group.dir, "System")
	raw, err := os.ReadFile(filepath.Join(dir, "desktop.private.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	var opts desktopBinding
	if err != nil || len(raw) > 16384 || json.Unmarshal(raw, &opts) != nil ||
		!classicID.MatchString(opts.Host) || !classicID.MatchString(opts.Local) ||
		!cleanName(opts.Name) || !filepath.IsAbs(opts.Pairing) || (opts.Switch != "" && !filepath.IsAbs(opts.Switch)) {
		return nil, errors.New("本机系统加速配置不完整")
	}
	for key, name := range opts.Names {
		if !classicID.MatchString(key) || !cleanName(name) {
			return nil, errors.New("设备名称无效")
		}
	}
	client, err := newClassic(opts.Pairing, opts.Address, opts.Host)
	if err != nil {
		return nil, err
	}
	client.localID, client.aliases = opts.Local, opts.Names
	opt, err := readSwitch(opts.Switch)
	if err != nil {
		return nil, err
	}
	unlock, err := lockInstance(dir)
	if err != nil {
		return nil, errors.New("系统加速控制台正在运行")
	}
	cfg, err := readConfig(dir, opts.Name, 0)
	if err != nil {
		unlock()
		return nil, err
	}
	a := newController(dir, cfg)
	d := &desktopSystem{engine: a, group: group, unlock: unlock}
	a.traces = group.traces
	a.legacy = client
	if err = a.bindClassic(); err == nil {
		go a.watchClassic()
		err = a.startSwitch(opt)
	}
	if err != nil {
		d.close()
		return nil, err
	}
	if err = d.enableGroup(opts); err != nil {
		d.close()
		return nil, err
	}
	if d.pool != nil {
		a.traceHost = d
	}
	return d, nil
}
func (d *desktopSystem) close() {
	if d.pool != nil {
		d.pool.listener.Close()
	}
	d.engine.close()
	d.unlock()
}

func systemReady(s snapshot, enabled bool) bool {
	if !enabled || !s.Online || s.Pending != "" || s.Busy || s.Mode != "pool" || s.Target != s.LocalID {
		return false
	}
	for _, node := range s.Devices {
		if node.ID == s.LocalID && node.Active && node.Online && node.Ready {
			return true
		}
	}
	return false
}

var programName = regexp.MustCompile(`(?i)^[\p{L}\p{N} ._()+\-]+\.exe$`)

func systemApps(names []string) (string, error) {
	seen := map[string]bool{}
	var list []string
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		if len(list) >= 32 || len([]rune(name)) > 110 || !programName.MatchString(name) {
			return "", errors.New("每行填写一个 .exe 程序名，最多 32 个")
		}
		seen[key] = true
		list = append(list, name)
	}
	return "save:" + strings.Join(list, "\n"), nil
}

// Tool identifiers are fixed. No executable, argument or path from the UI
// is ever passed to a shell, and group actions cannot launch local tools.
var desktopTools = []string{"browser", "edge", "steam", "diagnostics", "router", "guide"}

func (d *desktopSystem) toolPath(name string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	for _, k := range desktopTools {
		if k == name {
			p := filepath.Join(d.engine.dir, "Tools", k+".lnk")
			if f, err := os.Lstat(p); err == nil && f.Mode().IsRegular() {
				return p
			}
		}
	}
	return ""
}
func (d *desktopSystem) tools() []string {
	var out []string
	for _, k := range desktopTools {
		if d.toolPath(k) != "" {
			out = append(out, k)
		}
	}
	return out
}

func (d *desktopSystem) action(cmd command) (string, error) {
	switch cmd.Op {
	case "tool":
		path := d.toolPath(cmd.Name)
		if path == "" {
			return "", errors.New("此设备未安装该工具")
		}
		task := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), path)
		if err := task.Start(); err != nil {
			return "", errors.New("未能打开本机工具")
		}
		go task.Wait()
		return "", nil
	case "apps":
		op, err := systemApps(cmd.Extra)
		if err != nil {
			return "", err
		}
		c := d.engine.legacy
		c.changes.Lock()
		defer c.changes.Unlock()
		reply, err := c.exchange(d.engine.ctx, op)
		if err != nil {
			return "", err
		}
		if reply != "ok" {
			return "", errors.New("主机繁忙或程序名不可用，远程管理和游戏程序需保留原线路")
		}
		d.engine.notify()
		return "", nil
	case "browser-install", "browser-remove":
		return d.group.ctrl(cmd)
	case "select", "mode", "policy", "check", "router", "name":
		return d.engine.ctrl(cmd)
	}
	return "", errors.New("请在设备组中操作")
}
