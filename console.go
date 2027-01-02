package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webRoot embed.FS

type localAccess struct{ Addr, Key string }
type localUI struct {
	updates updater
	ctrl    *controller
	access  localAccess
	mu      sync.Mutex
	tickets map[string]time.Time
	server  *http.Server
	quit    chan struct{}
	done    sync.Once
}

func exportCSV(events []event) []byte {
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	_ = w.Write([]string{"时间", "类型", "事件"})
	cell := func(s string) string {
		v := strings.TrimSpace(s)
		if v != "" && strings.ContainsAny(v[:1], "=+-@") || strings.ContainsAny(s, "\n\r\t") {
			return "'" + s
		}
		return s
	}
	for _, e := range events {
		_ = w.Write([]string{e.At.Local().Format("2006-01-02 15:04:05"), cell(e.Kind), cell(e.Message)})
	}
	w.Flush()
	return buf.Bytes()
}
func readRuntime(dir string) (localAccess, error) {
	var r localAccess
	data, err := os.ReadFile(filepath.Join(dir, "runtime.json"))
	if err == nil && len(data) < 1024 && json.Unmarshal(data, &r) == nil && len(r.Key) == 64 {
		if p, e := netip.ParseAddrPort(r.Addr); e == nil && p.Addr().String() == "127.0.0.1" && p.Port() != 0 {
			return r, nil
		}
	}
	return localAccess{}, errors.New("当前目录中没有运行中的汇流实例")
}
func (r localAccess) call(path string, payload any) ([]byte, error) {
	method := "GET"
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
		method = "POST"
	}
	req, err := http.NewRequest(method, "http://"+r.Addr+"/api/"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.Key)
	req.Header.Set("Content-Type", "application/json")
	budget := 22 * time.Second
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: budget, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接本机控制台")
	}
	defer resp.Body.Close()
	limit := int64(2 << 20)
	if path == "trace" || path == "trace-stop" {
		limit = 8 << 20
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("本机控制台响应过大")
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		var v struct{ Error string }
		if json.Unmarshal(data, &v) == nil && v.Error != "" {
			return nil, errors.New(v.Error)
		}
		return nil, errors.New("本机控制端拒绝了请求")
	}
	return data, nil
}
func (r localAccess) launchURL() (string, error) {
	data, err := r.call("launch", struct{}{})
	if err != nil {
		return "", err
	}
	var info struct{ Ticket string }
	if json.Unmarshal(data, &info) != nil || len(info.Ticket) != 43 {
		return "", errors.New("启动凭据不可用")
	}
	return "http://" + r.Addr + "/#" + info.Ticket, nil
}
func (u *localUI) issue() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	for k, v := range u.tickets {
		if !now.Before(v) {
			delete(u.tickets, k)
		}
	}
	if len(u.tickets) >= 16 {
		u.tickets = map[string]time.Time{}
	}
	key := randText(32)
	u.tickets[digest(key)] = now.Add(60 * time.Second)
	return key
}
func (u *localUI) redeem(key string) bool {
	if len(key) != 43 {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	k := digest(key)
	expires := u.tickets[k]
	delete(u.tickets, k)
	return time.Now().Before(expires)
}
func (u *localUI) requestStop() { u.done.Do(func() { close(u.quit) }) }
func (u *localUI) handle(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; object-src 'none'; frame-ancestors 'none'; form-action 'none'; connect-src 'self'; img-src 'self' data:")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	origin := r.Header.Get("Origin")
	if ip != "127.0.0.1" || r.Host != u.access.Addr || (origin != "" && origin != "http://"+r.Host) || r.URL.IsAbs() || r.URL.RawQuery != "" {
		http.Error(w, "Forbidden", 403)
		return
	}
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/") {
		if path == "/" {
			path = "/index.html"
		}
		if r.Method != "GET" || !fs.ValidPath(strings.TrimPrefix(path, "/")) {
			http.NotFound(w, r)
			return
		}
		data, err := webRoot.ReadFile("web" + path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		t := map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".png": "image/png"}[filepath.Ext(path)]
		if t == "" {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", t)
		_, _ = w.Write(data)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	send := func(status int, data any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(data) }
	fail := func(status int, msg string) { send(status, map[string]string{"Error": msg}) }
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		fail(401, "请从应用重新打开窗口")
		return
	}
	if r.Method == "POST" {
		ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if ct != "application/json" {
			fail(415, "需要 JSON 数据")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 72<<10)
	}
	if path == "/api/session" && r.Method == "POST" && u.redeem(key) {
		send(200, map[string]string{"Key": u.access.Key})
		return
	}
	if len(key) != 64 || subtle.ConstantTimeCompare([]byte(key), []byte(u.access.Key)) != 1 {
		fail(401, "控制台会话已结束，请重新打开汇流")
		return
	}
	ctrl := u.ctrl
	system := strings.HasPrefix(path, "/api/system/")
	if system {
		if ctrl.desktop == nil {
			fail(404, "未配置系统加速")
			return
		}
		if !ctrl.unifiedHost() && !ctrl.state().Unified {
			ctrl = ctrl.desktop.engine
		} else {
			system = false
		}
		path = "/api/" + strings.TrimPrefix(path, "/api/system/")
		switch path {
		case "/api/state", "/api/action", "/api/browser-download", "/api/download-status", "/api/download", "/api/cancel-download", "/api/folder", "/api/events.csv":
		default:
			fail(404, "未找到操作")
			return
		}
	}
	if ctrl.desktop != nil && (path == "/api/download" || path == "/api/cancel-download" || path == "/api/download-status" || path == "/api/browser-download") && ctrl.state().Unified {
		if (path == "/api/download" || path == "/api/browser-download") && !canDownload(ctrl.state()) {
			fail(409, "请先将加速对象切换到本机")
			return
		}
		ctrl = ctrl.desktop.engine
	}
	switch r.Method + " " + path {
	case "POST /api/trace-start", "GET /api/trace", "POST /api/trace-stop":
		report, err := ctrl.traceAction(r.Context(), strings.TrimPrefix(path, "/api/"))
		if err != nil {
			fail(409, err.Error())
			return
		}
		send(200, report)
	case "GET /api/update/status", "POST /api/update/check", "POST /api/update/download", "POST /api/update/cancel", "POST /api/update/install":
		s, err := u.updates.action(u, strings.TrimPrefix(path, "/api/update/"))
		if err != nil {
			fail(409, err.Error())
			return
		}
		send(200, s)
		if s.Phase == "installing" {
			u.requestStop()
		}
	case "POST /api/launch":
		send(200, map[string]string{"Ticket": u.issue()})
	case "GET /api/state":
		s := ctrl.state()
		s.Solo = ctrl.solo
		s.Version = version
		s.LANListen = ""
		s.InvitationActive, s.InvitationUntilMS = nil, 0
		s.MobileSupported, s.MobileOpen, s.MobilePaired, s.MobilePaused = false, false, false, false
		// Never trust presentation flags supplied by a remote peer.
		s.SystemView, s.HasSystem, s.Tools = system, u.ctrl.desktop != nil, nil
		if system {
			s.Tools = u.ctrl.desktop.tools()
			group := u.ctrl
			group.mu.Lock()
			s.MobileSupported = group.cfg.Listen != "" && group.cfg.Parent == nil && group.mobile.start != nil
			s.MobilePaused = group.cfg.MobilePaused
			group.mu.Unlock()
		}
		if s.LocalHost {
			ctrl.mu.Lock()
			s.SavedListen = ctrl.cfg.Listen
			active := ctrl.invitation.Digest != "" && time.Now().Before(ctrl.invitation.Expiry)
			s.InvitationActive = &active
			if active {
				s.InvitationUntilMS = ctrl.invitation.Expiry.UnixMilli()
			}
			if !system && ctrl.cfg.Listen != "" && ctrl.cfg.Parent == nil && ctrl.mobile.start != nil {
				s.MobileSupported = true
				s.MobileOpen = ctrl.mobile.entry != nil
				s.MobilePaired = ctrl.hasMobileLocked()
				s.MobilePaused = ctrl.cfg.MobilePaused
			}
			if lan := ctrl.savedLANLocked(); lan != nil {
				s.LANListen = lan.Address
			}
			ctrl.mu.Unlock()
		}
		s.Download = ctrl.download.view()
		if s.Unified && ctrl.desktop != nil {
			s.Tools = ctrl.desktop.tools()
			sys := ctrl.desktop.engine.state()
			s.Extra = sys.Extra
			if sys.RouterURL != "" {
				s.RouterURL = sys.RouterURL
			}
			s.Download = ctrl.desktop.engine.download.view()
		}
		if !ctrl.solo {
			s.Interfaces = networkCards()
		}
		if s.Profile != "classic" && !ctrl.solo {
			for _, v := range []string{"manual", "clash", "router"} {
				if inputSupported(v) {
					s.Backends = append(s.Backends, v)
				}
			}
		}
		send(200, s)
	case "GET /api/events.csv":
		h.Set("Content-Type", "text/csv; charset=utf-8")
		h.Set("Content-Disposition", "attachment; filename=LinkFlow-events.csv")
		_, _ = w.Write(ctrl.eventsCSV())
	case "POST /api/browser-download":
		var msg nativeRequest
		d := json.NewDecoder(r.Body)
		if d.Decode(&msg) != nil || d.Decode(&struct{}{}) != io.EOF || msg.Op != "download" {
			fail(400, "下载参数无效")
			return
		}
		job := randText(16)
		if ctrl.desktop != nil && !canDownload(ctrl.state()) && systemReady(ctrl.desktop.engine.state(), true) {
			ctrl = ctrl.desktop.engine
		}
		if err := ctrl.requestDownload(msg.request(job)); err != nil {
			fail(409, err.Error())
			return
		}
		send(200, browserJob{Job: job})
	case "POST /api/download-status":
		var query browserJob
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&query) != nil || d.Decode(&struct{}{}) != io.EOF || !goodID(query.Job) {
			fail(400, "下载任务编号无效")
			return
		}
		job, ok := ctrl.download.jobStatus(query.Job)
		if !ok && ctrl.desktop != nil {
			job, ok = ctrl.desktop.engine.download.jobStatus(query.Job)
		}
		if !ok {
			fail(404, "下载任务不存在或回执已过期")
			return
		}
		send(200, job)
	case "GET /api/download-status":
		send(200, ctrl.download.view())
	case "POST /api/download":
		var q downloadRequest
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(&struct{}{}) != io.EOF {
			fail(400, "下载参数无效")
			return
		}
		if err := ctrl.requestDownload(q); err != nil {
			fail(409, err.Error())
			return
		}
		send(200, map[string]bool{"OK": true})
	case "POST /api/cancel-download":
		ctrl.download.cancelJob()
		send(200, map[string]bool{"OK": true})
	case "POST /api/folder":
		if err := ctrl.revealDownloads(); err != nil {
			fail(409, err.Error())
			return
		}
		send(200, map[string]bool{"OK": true})
	case "POST /api/action":
		var v command
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&v) != nil || d.Decode(&struct{}{}) != io.EOF {
			fail(400, "无效的请求格式")
			return
		}
		var value string
		var err error
		if system || (ctrl.desktop != nil && ctrl.state().Unified && (v.Op == "tool" || v.Op == "apps" || v.Op == "router")) {
			value, err = u.ctrl.desktop.action(v)
		} else {
			value, err = ctrl.ctrl(v)
		}
		if err != nil {
			var unavailable mobileUnavailable
			if !system && v.Op == "join" && errors.As(err, &unavailable) {
				send(409, map[string]any{"Error": err.Error(), "RetryMobile": true})
				return
			}
			fail(409, err.Error())
			return
		}
		result := map[string]string{"Value": value}
		if v.Op == "invite" {
			result["QR"] = qrCode(value)
		}
		send(200, result)
	case "POST /api/quit":
		if err := u.ctrl.prepareQuit(); err != nil {
			fail(409, err.Error())
			return
		}
		send(200, map[string]bool{"OK": true})
		u.requestStop()
	default:
		fail(404, "未找到操作")
	}
}
func newUI(a *controller) (*localUI, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	u := &localUI{ctrl: a, access: localAccess{listener.Addr().String(), randText(48)}, tickets: map[string]time.Time{}, quit: make(chan struct{})}
	u.server = &http.Server{Handler: http.HandlerFunc(u.handle), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
	data, _ := json.Marshal(u.access)
	if err = saveFile(filepath.Join(a.dir, "runtime.json"), data); err != nil {
		listener.Close()
		return nil, err
	}
	go func() {
		if u.server.Serve(listener) != http.ErrServerClosed {
			u.requestStop()
		}
	}()
	return u, nil
}
func (u *localUI) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	resetOwnedFile(u.ctrl.dir)
	if u.server.Shutdown(ctx) != nil {
		u.server.Close()
	}
}
func (a *controller) startProxy(port int) (net.Listener, error) {
	if !validProxyPort(port) {
		return nil, errors.New("代理端口需在 1024 到 65535 之间，0 表示自动选择")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, fmt.Errorf("本机端口 %d 不可用，请用 -proxy 0 选择空闲端口", port)
	}
	a.proxy = ln.Addr().String()
	go a.proxyLoop(ln)
	return ln, nil
}
