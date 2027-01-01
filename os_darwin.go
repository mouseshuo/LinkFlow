package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func markDownloaded(name string) error {
	return unix.Setxattr(name, "com.apple.quarantine", []byte(fmt.Sprintf("0083;%x;LinkFlow;", time.Now().Unix())), 0)
}

func bindSource(d *net.Dialer, ip string) error {
	idx, err := sourceIndex(ip)
	if err != nil {
		return err
	}
	d.Control = func(n, s string, c syscall.RawConn) error {
		var fail error
		if err := c.Control(func(fd uintptr) { fail = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_BOUND_IF, idx) }); err != nil {
			return err
		}
		return fail
	}
	return nil
}
func showApp(link string) error { return exec.Command("/usr/bin/open", link).Start() }
func hideProcess(cmd *exec.Cmd) {}
func coreBinary() string {
	if p := os.Getenv("LINKFLOW_MIHOMO"); filepath.IsAbs(p) {
		return p
	}
	return "/Applications/Clash Verge.app/Contents/MacOS/verge-mihomo"
}
func coreHome() string {
	return filepath.Join(os.Getenv("HOME"), "Library", "Application Support", "io.github.clash-verge-rev.clash-verge-rev")
}

const controlKey = "external-controller-unix"

func coreSocket(path string) (io.ReadWriteCloser, error) {
	p := filepath.Join("/var/run/clash-verge-service/users", strconv.Itoa(os.Getuid()), "verge-mihomo.sock")
	if path != p && !strings.HasPrefix(path, "/var/folders/") && !strings.HasPrefix(path, "/private/var/folders/") || filepath.Base(path) != "verge-mihomo.sock" || filepath.Clean(path) != path {
		return nil, errors.New("unexpected controller")
	}
	if st, e := os.Lstat(p); e == nil && st.Mode()&os.ModeSocket != 0 {
		path = p
	}
	return net.DialTimeout("unix", path, 1500*time.Millisecond)
}
