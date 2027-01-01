package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
)

func bindSource(d *net.Dialer, ip string) error { _, err := sourceIndex(ip); return err }
func markDownloaded(string) error               { return nil }
func showApp(link string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		fmt.Println("无图形环境。请在当前主机执行 linkflow status，或使用 CLI 管理。")
		return nil
	}
	return exec.Command("xdg-open", link).Start()
}
