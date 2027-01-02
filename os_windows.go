package main

import (
	"encoding/binary"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func bindSource(d *net.Dialer, ip string) error {
	idx, err := sourceIndex(ip)
	if err != nil {
		return err
	}
	d.Control = func(network, address string, c syscall.RawConn) error {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(idx))
		var problem error
		if err := c.Control(func(fd uintptr) {
			problem = syscall.SetsockoptInt(syscall.Handle(fd), syscall.IPPROTO_IP, 31, int(binary.NativeEndian.Uint32(b[:])))
		}); err != nil {
			return err
		}
		return problem
	}
	return nil
}
func lockInstance(dir string) (func(), error) {
	name, err := syscall.UTF16PtrFromString(filepath.Join(dir, "instance.lock"))
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return func() { syscall.CloseHandle(h) }, nil
}
func launchDesktopWindow(link string) error {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		if !filepath.IsAbs(base) {
			continue
		}
		binary := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(binary); err != nil {
			continue
		}
		return exec.Command(binary, "--app="+link, "--window-size=1190,829", "--no-first-run").Start()
	}
	return exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", link).Start()
}
func alertError(s string) {
	title, _ := syscall.UTF16PtrFromString("LinkFlow")
	body, _ := syscall.UTF16PtrFromString(s)
	_, _ = windows.MessageBox(0, body, title, windows.MB_ICONERROR)
}
func hideProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

// Preserve Windows Internet zone handling without recording the source URL.
func markDownloaded(name string) error {
	return os.WriteFile(name+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0600)
}

const controlKey = "external-controller-pipe"

func coreHome() string {
	return filepath.Join(os.Getenv("APPDATA"), "io.github.clash-verge-rev.clash-verge-rev")
}
func coreBinary() string {
	paths := []string{os.Getenv("LINKFLOW_MIHOMO")}
	for _, base := range []string{os.Getenv("ProgramFiles"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs")} {
		paths = append(paths, filepath.Join(base, "Clash Verge", "verge-mihomo.exe"), filepath.Join(base, "Clash Verge Rev", "verge-mihomo.exe"))
	}
	for _, s := range paths {
		if filepath.IsAbs(s) {
			if i, e := os.Stat(s); e == nil && !i.IsDir() {
				return s
			}
		}
	}
	return ""
}
func coreSocket(path string) (io.ReadWriteCloser, error) {
	if !strings.HasPrefix(path, "\\\\.\\pipe\\verge-mihomo-") || strings.ContainsAny(path[len("\\\\.\\pipe\\"):], "\\/") {
		return nil, errors.New("unexpected controller")
	}
	service := strings.Replace(path, "verge-mihomo-sidecar-release-", "verge-mihomo-production-", 1)
	if service != path {
		if h, e := os.OpenFile(service, os.O_RDWR, 0); e == nil {
			return h, nil
		}
	}
	for i := 0; i < 3; i++ {
		h, e := os.OpenFile(path, os.O_RDWR, 0)
		if e == nil {
			return h, nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return nil, errors.New("未检测到当前用户的 Clash Verge 控制接口")
}
