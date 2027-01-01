package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const nativeName = "io.github.mouseshuo.linkflow"
const chromeDownloadOption = "--enable-features=ParallelDownloading:enable_parallel_download/true/request_count/8/min_slice_size/524288/parallel_request_delay/0/parallel_request_remaining_time/0"

type browserManifest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Path        string   `json:"path"`
	Type        string   `json:"type"`
	Origins     []string `json:"allowed_origins"`
}

func browserDirectory(which string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if which != "chrome" && which != "edge" && which != "chromium" {
		return "", errors.New("请选择 chrome、edge 或 chromium")
	}
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(os.Getenv("LOCALAPPDATA"), "LinkFlow-Portable", "NativeMessagingHosts", which), nil
	case "darwin":
		key := map[string]string{"chrome": "Google/Chrome", "edge": "Microsoft Edge", "chromium": "Chromium"}[which]
		return filepath.Join(home, "Library", "Application Support", key, "NativeMessagingHosts"), nil
	case "linux":
		root, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		key := map[string]string{"chrome": "google-chrome", "edge": "microsoft-edge", "chromium": "chromium"}[which]
		return filepath.Join(root, key, "NativeMessagingHosts"), nil
	}
	return "", errors.New("当前平台不支持桌面浏览器扩展")
}
func configureBrowser(which string, remove bool) error {
	dir, err := browserDirectory(which)
	if err != nil {
		return err
	}
	name := filepath.Join(dir, nativeName+".json")
	if !filepath.IsAbs(name) {
		return errors.New("本机浏览器目录不可用")
	}
	if fi, err := os.Lstat(name); err == nil {
		var old browserManifest
		raw, err := os.ReadFile(name)
		if err != nil || !fi.Mode().IsRegular() || json.Unmarshal(raw, &old) != nil || old.Name != nativeName || len(old.Origins) != 1 || old.Origins[0] != extensionOrigin {
			return errors.New("已有不同的同名本机组件，未覆盖")
		}
		if current, e := os.Executable(); e != nil || standaloneHelper(old.Path) != standaloneHelper(current) {
			return errors.New("已注册另一种汇流下载组件，请先从原安装位置移除注册")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if remove {
		if err = registerBrowser(which, name, true); err != nil {
			return err
		}
		if err = os.Remove(name); os.IsNotExist(err) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return errors.New("找不到本机组件")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	manifest := browserManifest{nativeName, "LinkFlow download host", exe, "stdio", []string{extensionOrigin}}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = saveFile(name, raw); err != nil {
		return err
	}
	return registerBrowser(which, name, false)
}
func browserPath() string {
	var paths []string
	switch runtime.GOOS {
	case "windows":
		for _, d := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
			if filepath.IsAbs(d) {
				paths = append(paths, filepath.Join(d, "Google", "Chrome", "Application", "chrome.exe"))
			}
		}
	case "darwin":
		paths = append(paths, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	case "linux":
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium"} {
			if f, err := exec.LookPath(name); err == nil {
				paths = append(paths, f)
			}
		}
	}
	for _, f := range paths {
		if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() && filepath.IsAbs(f) {
			return f
		}
	}
	return ""
}
func (a *controller) startBrowser() error {
	bin := browserPath()
	if bin == "" {
		return errors.New("未找到 Google Chrome，请改用多路下载")
	}
	st := a.state()
	if !a.solo && !canDownload(st) {
		return errors.New("请先把加速目标切换到本机")
	}
	profile := filepath.Join(a.dir, "DownloadBrowser")
	if !filepath.IsAbs(profile) {
		return errors.New("无法创建独立浏览器目录")
	}
	args := []string{"--user-data-dir=" + profile, "--no-default-browser-check", "--no-first-run", chromeDownloadOption, "--disable-http2", "--disable-quic"}
	if !a.solo {
		if !strings.HasPrefix(st.Proxy, "127.0.0.1:") {
			return errors.New("本机代理未就绪")
		}
		args = append(args, "--proxy-server=socks5://"+st.Proxy, "--proxy-bypass-list=<local>;127.0.0.1;10.0.0.0/8;172.16.0.0/12;192.168.0.0/16;100.64.0.0/10")
	}
	cmd := exec.Command(bin, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法打开 Chrome，请使用文件直链")
	}
	go cmd.Wait()
	return nil
}
