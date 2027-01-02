package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func init() {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return
	}
	exe := filepath.Join(dir, "Tailscale", "tailscale.exe")
	if i, err := os.Stat(exe); err == nil && i.Mode().IsRegular() {
		startMobileEntry = func(ctx context.Context) (*mobileEntry, error) { return startFunnel(ctx, exe) }
	}
}

type funnelStatus struct {
	TCP         map[string]struct{ TCPForward, TerminateTLS string }
	AllowFunnel map[string]bool
	Foreground  map[string]funnelStatus
}

func (s funnelStatus) portInUse() bool {
	if _, ok := s.TCP[mobilePort]; ok {
		return true
	}
	for _, child := range s.Foreground {
		if child.portInUse() {
			return true
		}
	}
	return false
}

func (s funnelStatus) routes(addr, target string) bool {
	rule, ok := s.TCP[mobilePort]
	if ok && rule.TCPForward == target && rule.TerminateTLS == strings.TrimSuffix(addr, ":"+mobilePort) && s.AllowFunnel[addr] {
		return true
	}
	for _, child := range s.Foreground {
		if child.routes(addr, target) {
			return true
		}
	}
	return false
}

func startFunnel(parent context.Context, exe string) (*mobileEntry, error) {
	startup, stop := context.WithTimeout(parent, 16*time.Second)
	defer stop()
	query := func(out any, args ...string) bool {
		cmd := exec.CommandContext(startup, exe, args...)
		hideProcess(cmd)
		b, err := cmd.Output()
		return err == nil && json.Unmarshal(b, out) == nil
	}
	var status struct {
		BackendState string
		Self         struct {
			DNSName      string
			Capabilities []string
		}
	}
	if !query(&status, "status", "--json") || status.BackendState != "Running" {
		return nil, errors.New("请在主机上启动并连接 Tailscale")
	}
	addr := strings.TrimSuffix(status.Self.DNSName, ".") + ":" + mobilePort
	enabled := false
	for _, c := range status.Self.Capabilities {
		if c == "funnel" {
			enabled = true
		}
	}
	if !enabled || !mobileEndpoint(addr) {
		return nil, errors.New("当前主机未获 Tailscale Funnel 权限，请检查主机的专网设置")
	}
	var old funnelStatus
	if !query(&old, "funnel", "status", "--json") || old.portInUse() {
		return nil, errors.New("无法确认跨网端口 8443 空闲，未更改原有服务")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法开启本机跨网接入服务")
	}
	target := l.Addr().String()
	// A foreground mapping goes away with its owner. Never reset the tailnet
	// configuration or forward the HTTP console, proxy or primary peer port.
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, exe, "funnel", "--tls-terminated-tcp="+mobilePort, "tcp://"+target)
	hideProcess(cmd)
	if err = cmd.Start(); err != nil {
		l.Close()
		cancel()
		return nil, errors.New("主机无法启动跨网服务")
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); l.Close(); close(done) }()
	ticker := time.NewTicker(450 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			cancel()
			return nil, errors.New("跨网服务已退出，请检查主机网络和 Funnel 权限")
		case <-startup.Done():
			cancel()
			l.Close()
			return nil, errors.New("跨网入口未就绪，已取消此次开启")
		case <-ticker.C:
			var state funnelStatus
			if query(&state, "funnel", "status", "--json") && state.routes(addr, target) {
				return &mobileEntry{Listener: l, addr: addr, cancel: cancel}, nil
			}
		}
	}
}
