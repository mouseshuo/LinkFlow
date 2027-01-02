package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const releaseAPI = "https://api.github.com/repos/mouseshuo/LinkFlow/releases/latest"
const releaseRoot = "https://github.com/mouseshuo/LinkFlow/releases/download/"
const maxUpdateSize = 256 << 20

type updateInfo struct {
	Current, Latest, Phase, Message, File, SHA256, Install string
	Bytes, Total                                           int64
}

type updater struct {
	mu     sync.Mutex
	status updateInfo
	cancel context.CancelFunc
}

type githubRelease struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
	Assets            []struct {
		Name, Digest string
		Size         int64
	}
}

func releaseFile(platform, arch string) string {
	switch platform {
	case "android":
		return "LinkFlow-Android.apk"
	case "darwin":
		return "LinkFlow-macOS-universal.zip"
	case "linux":
		if arch == "mipsle" {
			return "LinkFlow-OpenWrt-mipsle.tar.gz"
		}
	}
	if arch == "amd64" {
		arch = "x64"
	} else if arch != "arm64" {
		return ""
	}
	switch platform {
	case "windows":
		return "LinkFlow-Windows-" + arch + ".zip"
	case "linux":
		return "LinkFlow-Linux-" + arch + ".tar.gz"
	}
	return ""
}

// Only stable, canonical three-component versions can form part of an asset URL.
func releaseNumber(v string) (int64, error) {
	parts := strings.Split(v, ".")
	var n int64
	if len(parts) == 3 {
		for _, part := range parts {
			value, err := strconv.ParseUint(part, 10, 20)
			if err != nil || strconv.FormatUint(value, 10) != part {
				return 0, errors.New("发布版本号格式不正确")
			}
			n = n<<20 | int64(value)
		}
		return n, nil
	}
	return 0, errors.New("发布版本号格式不正确")
}

func (r githubRelease) selectUpdate(current, platform, arch string) (updateInfo, error) {
	s := updateInfo{Current: current, Latest: strings.TrimPrefix(r.Tag, "v"), Phase: "current"}
	latest, e1 := releaseNumber(s.Latest)
	here, e2 := releaseNumber(current)
	if r.Draft || r.Prerelease || r.Tag != "v"+s.Latest || e1 != nil || e2 != nil {
		return s, errors.New("没有可用的正式版信息")
	}
	if latest <= here {
		return s, nil
	}
	s.File = releaseFile(platform, arch)
	for _, asset := range r.Assets {
		if asset.Name == "" || asset.Name != s.File {
			continue
		}
		sha, ok := strings.CutPrefix(asset.Digest, "sha256:")
		decoded, err := hex.DecodeString(sha)
		if !ok || err != nil || len(decoded) != sha256.Size || asset.Size <= 0 || asset.Size > maxUpdateSize || s.Total != 0 {
			return s, errors.New("更新包信息或校验值无效，已停止更新")
		}
		s.SHA256 = hex.EncodeToString(decoded)
		s.Total = asset.Size
	}
	if s.Total == 0 {
		return s, errors.New("新版本暂未提供本机的安装包，请稍后重试")
	}
	s.Phase = "available"
	s.Install = "folder"
	if platform == "android" || platform == "windows" {
		s.Install = platform
	}
	return s, nil
}

func releaseGET(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "LinkFlow/"+version)
	req.Header.Set("Accept-Encoding", "identity")
	client := http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		u := req.URL
		if len(via) > 5 || u.Scheme != "https" || u.User != nil || (u.Host != "github.com" && u.Host != "release-assets.githubusercontent.com" && u.Host != "objects.githubusercontent.com") {
			return errors.New("更新地址无效")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 GitHub，请检查网络后重试")
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		if resp.StatusCode == 403 || resp.StatusCode == 429 {
			return nil, errors.New("GitHub 暂时限制访问，请稍后重试")
		}
		return nil, fmt.Errorf("更新服务暂时不可用（HTTP %d）", resp.StatusCode)
	}
	return resp, nil
}

func checkRelease(ctx context.Context) (updateInfo, error) {
	resp, err := releaseGET(ctx, releaseAPI)
	if err != nil {
		return updateInfo{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	var r githubRelease
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &r) != nil {
		return updateInfo{}, errors.New("未能读取 GitHub 正式版信息")
	}
	return r.selectUpdate(version, runtime.GOOS, runtime.GOARCH)
}

func updateDirectory(c *controller) (string, error) {
	if runtime.GOOS == "windows" || runtime.GOOS == "android" {
		return filepath.Join(c.dir, "updates"), nil
	}
	dir, err := c.downloadDirectory()
	return filepath.Join(dir, "updates"), err
}

type updateProgress func(int)

func (p updateProgress) Write(b []byte) (int, error) { p(len(b)); return len(b), nil }

func storeUpdate(dir string, s updateInfo, src io.Reader, progress updateProgress) error {
	if err := ensureDir(dir); err != nil {
		return errors.New("更新目录不可用，请检查存储权限")
	}
	f, err := os.CreateTemp(dir, ".partial-*")
	if err != nil {
		return errors.New("无法创建更新文件")
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h, progress), io.LimitReader(src, s.Total+1))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.New("下载中断，请检查网络和剩余空间")
	}
	if n != s.Total || hex.EncodeToString(h.Sum(nil)) != s.SHA256 {
		return errors.New("安装包大小或 SHA-256 校验不符，已丢弃本次下载")
	}
	if os.Rename(f.Name(), filepath.Join(dir, s.File)) != nil {
		return errors.New("无法保存更新，请关闭正在使用的安装包")
	}
	return nil
}

func (u *updater) run(ctx context.Context, c *controller, s updateInfo) {
	var err error
	if s.Phase == "checking" {
		s, err = checkRelease(ctx)
	} else {
		var dir string
		dir, err = updateDirectory(c)
		if err == nil {
			var resp *http.Response
			resp, err = releaseGET(ctx, releaseRoot+"v"+s.Latest+"/"+s.File)
			if err == nil {
				defer resp.Body.Close()
				err = storeUpdate(dir, s, resp.Body, func(n int) { u.mu.Lock(); u.status.Bytes += int64(n); u.mu.Unlock() })
				s.Phase = "ready"
				s.Bytes = s.Total
			}
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if ctx.Err() == context.Canceled {
		s = updateInfo{Current: version, Phase: "cancelled"}
	} else if err != nil {
		s = updateInfo{Current: version, Phase: "error", Message: err.Error()}
	}
	u.status = s
	u.cancel()
	u.cancel = nil
}

func (u *updater) action(ui *localUI, op string) (updateInfo, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.status
	switch op {
	case "status":
		return s, nil
	case "cancel":
		if u.cancel != nil {
			u.cancel()
		}
		return s, nil
	}
	if u.cancel != nil || s.Phase == "installing" {
		return s, nil
	}
	switch op {
	case "check", "download":
		timeout := 18 * time.Second
		if op == "check" {
			s = updateInfo{Current: version, Phase: "checking"}
		} else {
			if s.Phase != "available" {
				return s, errors.New("请先检查更新")
			}
			timeout = 10 * time.Minute
			s.Phase = "downloading"
		}
		ctx, cancel := context.WithTimeout(ui.ctrl.ctx, timeout)
		u.cancel = cancel
		u.status = s
		go u.run(ctx, ui.ctrl, s)
	case "install":
		if s.Phase != "ready" {
			return s, errors.New("请先下载更新")
		}
		if s.Install == "folder" {
			return s, ui.ctrl.revealDownloads()
		}
		if s.Install != "windows" || installDesktop == nil {
			return s, errors.New("请使用本机安装器")
		}
		if ui.ctrl.download.view().Running || ui.ctrl.desktop != nil && ui.ctrl.desktop.engine.download.view().Running {
			return s, errors.New("请先完成或取消文件下载")
		}
		if err := installDesktop(ui, s); err != nil {
			return s, err
		}
		s.Phase = "installing"
		u.status = s
	default:
		return s, errors.New("未知更新操作")
	}
	return s, nil
}

var installDesktop func(*localUI, updateInfo) error
