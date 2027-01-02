package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mouseshuo/LinkFlow/internal/segments"
)

// Only the local authenticated UI can start a download. Peers never receive
// the URL, output file, request headers, local path or progress object.
type transferView struct {
	ByExit                       []contribution `json:",omitempty"`
	SystemTotals                 bool           `json:",omitempty"`
	ID                           string
	Name, State, Message, SHA256 string
	Started                      time.Time
	Received, Total              int64
	Rate                         float64
	Connections                  int
	Parallel, Running, Mobile    bool
}
type transferManager struct {
	shared   atomic.Pointer[transferTotals]
	totals   *transferTotals
	mu       sync.Mutex
	job      transferView
	cancel   context.CancelCauseFunc
	done     chan struct{}
	receipts []downloadReceipt
}

const (
	receiptTTL   = 2 * time.Minute
	receiptLimit = 32
)

type downloadReceipt struct {
	view    transferView
	expires time.Time
}

func (m *transferManager) pruneReceiptsLocked(now time.Time) {
	m.receipts = slices.DeleteFunc(m.receipts, func(r downloadReceipt) bool {
		return !now.Before(r.expires)
	})
}

// A new transfer can start before the native host's next poll. Keep browser
// terminal states under the same lock as the transition out of Running.
func (m *transferManager) saveReceiptLocked() {
	now := time.Now()
	m.pruneReceiptsLocked(now)
	if len(m.receipts) == receiptLimit {
		m.receipts = slices.Delete(m.receipts, 0, 1)
	}
	m.receipts = append(m.receipts, downloadReceipt{m.job, now.Add(receiptTTL)})
}

func (m *transferManager) jobStatus(id string) (transferView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneReceiptsLocked(time.Now())
	if m.job.Running && m.job.ID == id && id != "" {
		return m.job, true
	}
	for _, r := range m.receipts {
		if r.view.ID == id {
			return r.view, true
		}
	}
	return transferView{}, false
}

type downloadRequest struct {
	releaseHold   func()
	trace         *traceSession
	totals        *transferTotals
	job           string
	browser       *nativeRequest
	URL, Name     string
	Workers       int
	UseVerifiedIP bool
}

func (m *transferManager) view() transferView {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.job
	if m.totals != nil {
		s.ByExit = m.totals.snapshot()
		s.SystemTotals = m.totals.system
	}
	return s
}
func (m *transferManager) cancelJob() <-chan struct{} {
	return m.interrupt(errUserCancel)
}
func (m *transferManager) interrupt(cause error) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel(cause)
	}
	if m.done == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return m.done
}
func (a *controller) downloadDirectory() (string, error) {
	if runtime.GOOS == "android" {
		return filepath.Join(a.dir, "Downloads"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errors.New("无法确定本机下载文件夹")
	}
	return filepath.Join(home, "Downloads", "LinkFlow"), nil
}
func (a *controller) revealDownloads() error {
	dir, err := a.downloadDirectory()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return errors.New("下载目录不可用")
	}
	var program string
	switch runtime.GOOS {
	case "windows":
		program = filepath.Join(os.Getenv("SystemRoot"), "explorer.exe")
	case "darwin":
		program = "/usr/bin/open"
	case "linux":
		program = "xdg-open"
	default:
		return errors.New("此设备不支持打开文件夹")
	}
	cmd := exec.Command(program, dir)
	if cmd.Start() != nil {
		return errors.New("请在用户下载目录中打开 LinkFlow 文件夹")
	}
	go cmd.Wait()
	return nil
}
func safeFilename(raw string) bool {
	if len(raw) == 0 || len(raw) > 190 || !utf8.ValidString(raw) || !filepath.IsLocal(raw) || strings.TrimSpace(raw) != raw || strings.HasSuffix(raw, ".") || strings.HasPrefix(raw, ".") || strings.ContainsAny(raw, "<>:\"/\\|?*") {
		return false
	}
	v := strings.ToUpper(strings.Split(raw, ".")[0])
	if v == "NUL" || v == "CON" || v == "PRN" || v == "AUX" || len(v) == 4 && (strings.HasPrefix(v, "COM") || strings.HasPrefix(v, "LPT")) && strings.Contains("0123456789", v[3:]) {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}
func validateDownload(u *url.URL) bool {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || len(u.String()) > 8192 || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.Host == "" || !validHost(u.Hostname()) {
		return false
	}
	if u.Host != u.Hostname() && u.Host != net.JoinHostPort(u.Hostname(), u.Port()) {
		return false
	}
	return u.Port() == "" || webPort(u.Port())
}
func (a *controller) fileClient() *http.Client {
	transport := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 12 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second, MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := a.fileDial(ctx, addr)
			if plan := planFor(ctx, addr); err == nil && plan.used != nil && fileAddress(c).reused {
				plan.used.Store(true)
			}
			return c, err
		},
	}
	return &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 || !validateDownload(req.URL) || len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("redirect not allowed")
		}
		req.Header.Del("Referer")
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
		return nil
	}}
}
func canDownload(s snapshot) bool {
	if s.ControlOnly || !s.Online || s.Busy || s.Issue != "" || s.Pending != "" || s.Mode != "pool" || s.Target != s.LocalID || !s.Enabled ||
		s.Assist != nil && s.Assist.Phase == "switching" {
		return false
	}
	dev := slices.ContainsFunc(s.Devices, func(d device) bool { return d.ID == s.LocalID && d.Online && d.Ready && d.Active })
	return dev && slices.ContainsFunc(s.Lanes, func(l laneView) bool { return l.Available })
}
func (a *controller) requestDownload(q downloadRequest) error {
	system := a.legacy != nil && a.legacy.localID != ""
	if a.legacy != nil && !system {
		return errors.New("请在接收文件的设备上打开多路下载")
	}
	if q.Workers == 0 {
		q.Workers = 8
	}
	if q.Workers < 1 || q.Workers > 16 {
		return errors.New("请设置 1 到 16 个并发连接")
	}
	u, err := url.Parse(strings.TrimSpace(q.URL))
	if err != nil || !validateDownload(u) {
		return errors.New("需要公网 HTTP 或 HTTPS 文件直链，不带登录凭据或片段")
	}
	if q.UseVerifiedIP && (system || a.solo || q.browser != nil || u.Scheme != "https") {
		return errors.New("虚拟地址兼容只适用于设备组内手动添加的 HTTPS 下载")
	}
	if q.Name == "" {
		q.Name = filepath.Base(u.Path)
		if !safeFilename(q.Name) {
			q.Name = "download-" + time.Now().Format("20060102-150405") + ".bin"
		}
	}
	if !safeFilename(q.Name) {
		return errors.New("请使用不含路径或特殊符号的文件名")
	}
	dir, err := a.downloadDirectory()
	if err != nil {
		return err
	}
	s := a.state()
	if !a.solo && !canDownload(s) && !systemReady(s, system) {
		return errors.New("请先将加速对象切换到本机，等待接入完成")
	}
	client := a.fileClient()
	if q.browser != nil {
		if err := q.browser.check(u, q.Name); err != nil {
			return err
		}
		q.browser.configure(client)
	}
	var heldScope context.Context
	var handedOff bool
	// The native service owns mapped devices. Only a receiver under
	// portable control can reserve a file on that group's active route.
	mapped := s.Unified && slices.ContainsFunc(s.Devices, func(d device) bool { return d.ID == s.LocalID && d.SystemDevice })
	if s.Profile == "member" && !s.ControlOnly && !mapped && s.Assist != nil && s.Assist.Hold {
		a.mu.Lock()
		p := a.parent
		heldScope = a.forward.ctx
		a.mu.Unlock()
		if p == nil {
			return errAssistBusy
		}
		q.releaseHold, err = a.receiverHolds.acquire(a.ctx, heldScope, p.session, s.Revision)
		if err != nil {
			return errAssistBusy
		}
		defer func() {
			if !handedOff {
				q.releaseHold()
			}
		}()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if heldScope != nil && (a.forward.ctx != heldScope || heldScope.Err() != nil) {
		return errAssistBusy
	}
	if now := a.snapshotLocked(); !a.solo && ((!canDownload(now) && !systemReady(now, system)) || a.quitting) {
		return errors.New("当前线路或加速设备已经变化，请确认后重试")
	}
	if !a.solo && !system {
		q.totals = newTransferTotals(s.Lanes)
		if q.UseVerifiedIP {
			q.totals.site = &verifiedSite{}
		}
		client.Transport = trackedTransport{client.Transport, q.totals}
	} else if systemTransferMeter != nil {
		q.totals = newTransferTotals(nil)
		if system {
			for i, l := range s.Lanes {
				q.totals.names["system"+strconv.Itoa(i)] = l.Name
			}
		}
		q.totals.system = true
	}
	err = a.startFile(q, u.String(), dir, client)
	handedOff = err == nil
	return err
}
func (a *controller) startFile(req downloadRequest, url, dir string, client *http.Client) error {
	m := &a.download
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.fileHandoff() || a.traceHost != nil && a.traceHost.group.fileHandoff() {
		return errors.New("正在确认新的接收设备，请稍后再试")
	}
	if a.ctx.Err() != nil || m.job.Running {
		return errors.New("已有文件正在下载")
	}
	if !safeFilename(req.Name) || !filepath.IsAbs(dir) || os.MkdirAll(dir, 0700) != nil {
		return errors.New("无法创建下载目录")
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("请使用本机真实下载目录")
	}
	dst := filepath.Join(dir, req.Name)
	if _, err = os.Lstat(dst); !os.IsNotExist(err) {
		return errors.New("该文件已存在，请更换保存名称")
	}
	file, err := os.CreateTemp(dir, ".linkflow-transfer-*.part")
	if err != nil {
		return errors.New("无法创建临时文件，请检查磁盘空间和权限")
	}
	ctx, cancel := context.WithCancelCause(a.ctx)
	m.cancel = cancel
	m.done = make(chan struct{})
	m.job = transferView{Name: req.Name, State: "准备中", Message: "正在检测服务器是否支持分段。", Started: time.Now(), Total: -1, Running: true, Mobile: runtime.GOOS == "android"}
	m.job.ID = req.job
	m.totals = req.totals
	req.trace = a.traces.current()
	go m.run(ctx, cancel, client, file, dst, url, req)
	return nil
}

var (
	errUserCancel    = errors.New("download canceled by user")
	errRouteChanged  = errors.New("download route changed")
	errTransferStall = errors.New("download progress stalled")
)

func (m *transferManager) run(ctx context.Context, cancel context.CancelCauseFunc, client *http.Client, f *os.File, dst, src string, req downloadRequest) {
	if req.releaseHold != nil {
		defer req.releaseHold()
	}
	workers := req.Workers
	defer cancel(nil)
	defer client.CloseIdleConnections()
	lastAt := time.Now()
	var previous int64
	var hash string
	// Cancel stalled response bodies too, not just connection setup.
	guard := time.AfterFunc(100*time.Second, func() { cancel(errTransferStall) })
	defer guard.Stop()
	report := func(p segments.Progress) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if p.Received > m.job.Received {
			guard.Reset(100 * time.Second)
		}
		m.job.Received = p.Received
		m.job.Total = p.Total
		m.job.Connections = p.Connections
		m.job.Parallel = p.Parallel
		m.job.State = "下载中"
		if p.Parallel {
			m.job.Message = fmt.Sprintf("%d 个并行请求，按可用出口调度。", p.Connections)
		} else if workers == 1 {
			m.job.Message = "已指定单连接。"
		} else {
			m.job.Message = "服务器未提供可安全分段的响应，使用单连接。"
		}
		if dt := time.Since(lastAt).Seconds(); dt >= .35 {
			m.job.Rate = float64(p.Received-previous) / dt
			previous = p.Received
			lastAt = time.Now()
		}
	}
	var finish func()
	if req.totals != nil && req.totals.system && systemTransferMeter != nil {
		finish = systemTransferMeter(ctx, req.totals)
		m.shared.Store(req.totals)
	}
	job := req.trace.begin("file", "", "")
	if job != nil {
		job.publish()
		// The client and its transport wrappers are private to this job.
		local := *client
		local.Transport = traceTransport{client.Transport}
		client = &local
		ctx = segments.WithObserver(ctx, job.observe)
	}
	err := segments.Fetch(ctx, client, src, f, workers, report)
	if totals := m.shared.Swap(nil); totals != nil {
		totals.Lock()
		totals.sharedDone = true
		totals.Unlock()
	}
	if req.totals != nil && req.totals.site != nil {
		req.totals.site.clear()
	}
	if finish != nil {
		finish()
	}
	guard.Stop()
	if err == nil && req.browser != nil && req.browser.ExpectedBytes > 0 {
		info, e := f.Stat()
		if e != nil || info.Size() != req.browser.ExpectedBytes {
			err = errors.New("下载长度变化")
		}
	}
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		m.mu.Lock()
		m.job.State = "计算摘要"
		m.job.Message = "正在读取本地文件并计算 SHA-256。"
		m.mu.Unlock()
		if _, err = f.Seek(0, io.SeekStart); err == nil {
			h := sha256.New()
			if _, err = io.Copy(h, f); err == nil {
				hash = hex.EncodeToString(h.Sum(nil))
			}
		}
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	stage := "transfer"
	if err == nil {
		stage = "mark"
		err = markDownloaded(f.Name())
		if err == nil {
			stage = "publish"
			err = publishDownload(f.Name(), dst, runtime.GOOS == "android")
		}
	}
	_ = os.Remove(f.Name())
	m.mu.Lock()
	defer m.mu.Unlock()
	m.job.Running = false
	m.job.Rate = 0
	m.cancel = nil
	switch {
	case err == nil:
		m.job.State = "已完成"
		m.job.SHA256 = hash
		m.job.Message = "已保存到用户下载目录的 LinkFlow 文件夹。"
		if m.job.Mobile {
			m.job.Message = "已保存在应用内，可导出到自己选择的位置。"
		}
	case ctx.Err() != nil:
		m.job.State = "已停止"
		m.job.Message = "已取消或长时间未收到数据。未提交临时文件。"
	default:
		m.job.State = "未完成"
		m.job.Message = "请检查直链是否需要登录、文件是否变化、网络或磁盘是否可用。"
		if stage == "mark" {
			m.job.Message = "无法写入下载安全标记，请检查下载目录的文件系统。"
		}
		if stage == "publish" {
			m.job.Message = "无法保存已下载的文件，请检查同名文件和目录权限。"
		}
	}
	if req.browser != nil && m.job.ID != "" {
		m.saveReceiptLocked()
	}
	if job != nil {
		if err == nil {
			job.row.Written = m.job.Received
		} else {
			job.row.Cause = transferCause(ctx, err)
		}
		job.finish(traceEnd(err))
	}
	close(m.done)
}

// Desktop hard links never overwrite a file created during a download.
// Android disallows hard links for apps. In our app-private directory
// reserve a fresh name exclusively, then replace only our own empty file.
func publishDownload(tmp, dst string, privateMobile bool) error {
	if !privateMobile {
		return os.Link(tmp, dst)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	original, err := f.Stat()
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	same := func() bool {
		st, e := os.Lstat(dst)
		return e == nil && st.Mode().IsRegular() && st.Size() == 0 && os.SameFile(original, st)
	}
	if !same() {
		return errors.New("保存位置已被占用")
	}
	err = os.Rename(tmp, dst)
	if err != nil && same() {
		_ = os.Remove(dst)
	}
	return err
}
