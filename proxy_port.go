package main

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"syscall"
)

func (c *controller) startAndroidProxy() (net.Listener, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	previous := c.cfg.ProxyPort
	if !validProxyPort(previous) {
		return nil, errors.New("代理端口无效")
	}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: previous}
	ln, err := net.ListenTCP("tcp4", addr)
	// Winsock reports WSAEADDRINUSE separately from syscall.EADDRINUSE.
	if previous != 0 && (errors.Is(err, syscall.EADDRINUSE) ||
		runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10048))) {
		addr.Port = 0
		ln, err = net.ListenTCP("tcp4", addr)
	}
	if err != nil {
		return nil, errors.New("代理端口不可用")
	}

	// Keep the socket bound through the save, before accepting any traffic.
	port := ln.Addr().(*net.TCPAddr).Port
	if port == 0 || !validProxyPort(port) {
		ln.Close()
		return nil, errors.New("代理端口无效")
	}
	if port != previous {
		cfg := c.cfg.copy()
		cfg.ProxyPort = port
		if err := c.updateLocked(cfg); err != nil {
			ln.Close()
			return nil, err
		}
		if previous != 0 {
			c.note = fmt.Sprintf("原代理端口 %d 已被占用，请将本机代理重新配置为 %s。", previous, ln.Addr())
			c.eventLocked("异常", c.note)
		}
	}
	c.proxy = ln.Addr().String()
	go c.proxyLoop(ln)
	return ln, nil
}
