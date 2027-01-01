package main

import (
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Each call follows a fresh Android startup and releases the port before returning.
func androidProxyStartup(t *testing.T, dir string, initial int) snapshot {
	t.Helper()
	cfg, err := readConfig(dir, "Phone", initial)
	if err != nil {
		t.Fatal(err)
	}
	c := newController(dir, cfg)
	defer c.close()
	ln, err := c.startAndroidProxy()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)
	s := c.state()
	if addr.IP.String() != "127.0.0.1" || addr.Port < 1024 || s.Proxy != addr.String() {
		t.Fatalf("unexpected listener %v or advertised address %q", addr, s.Proxy)
	}
	saved, err := readConfig(dir, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg.ProxyPort != addr.Port || saved.ProxyPort != addr.Port || saved.Local != cfg.Local {
		t.Fatalf("proxy config mismatch: active %d, saved %d, bound %d", c.cfg.ProxyPort, saved.ProxyPort, addr.Port)
	}
	return s
}

func TestAndroidProxyReuse(t *testing.T) {
	dir := t.TempDir()
	first := androidProxyStartup(t, dir, 0)
	next := androidProxyStartup(t, dir, 0)
	if first.Proxy != next.Proxy || first.Note != "" || next.Note != "" || len(first.Events)+len(next.Events) != 0 {
		t.Fatalf("unexpected change: %s (%q) -> %s (%q)", first.Proxy, first.Note, next.Proxy, next.Note)
	}
}

func TestAndroidProxyOccupied(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	dir := t.TempDir()
	port := busy.Addr().(*net.TCPAddr).Port
	s := androidProxyStartup(t, dir, port)
	if s.Proxy == busy.Addr().String() || !strings.Contains(s.Note, strconv.Itoa(port)) ||
		!strings.Contains(s.Note, s.Proxy) || !strings.Contains(s.Note, "重新配置") ||
		len(s.Events) != 1 || s.Events[0].Message != s.Note {
		t.Fatalf("expected port change notice, got %s, %q, %v", s.Proxy, s.Note, s.Events)
	}
	next := androidProxyStartup(t, dir, 0)
	if next.Proxy != s.Proxy || next.Note != "" || len(next.Events) != 0 {
		t.Fatalf("replacement port not reused silently: %s -> %s (%q)", s.Proxy, next.Proxy, next.Note)
	}
}

func TestAndroidProxySaveFailure(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for name, port := range map[string]int{"first": 0, "occupied": busy.Addr().(*net.TCPAddr).Port} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cfg, err := readConfig(dir, "Phone", port)
			if err != nil {
				t.Fatal(err)
			}
			// A missing directory fails even when running with elevated permissions.
			c := newController(filepath.Join(dir, "missing"), cfg)
			defer c.close()
			ln, err := c.startAndroidProxy()
			if ln != nil {
				ln.Close()
				t.Fatal("returned a listener after a failed save")
			}
			if err == nil || c.cfg.ProxyPort != port || c.proxy != "" || c.note != "" || len(c.log) != 0 {
				t.Fatalf("failed save published proxy state: err=%v port=%d proxy=%q note=%q", err, c.cfg.ProxyPort, c.proxy, c.note)
			}
		})
	}
}
