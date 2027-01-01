package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Chromium supplies the caller origin on the command line. The native host
// manifest also restricts invocation to this one unpacked extension ID.
const extensionOrigin = "chrome-extension://ippnlefkcakijpcebeemnajhoghnleeb/"

type nativeRequest struct {
	Op, URL, Filename string
	Workers           int
	ExpectedBytes     int64
	Automatic         bool
}
type browserJob struct{ Job string }
type nativeResult struct {
	OK      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
	Name    string `json:"name,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

func nativeError(msg string) nativeResult { return nativeResult{Error: msg} }
func (n nativeRequest) request(id string) downloadRequest {
	if n.Workers == 0 {
		n.Workers = 8
	}
	return downloadRequest{job: id, browser: &n, URL: n.URL, Name: n.Filename, Workers: n.Workers}
}
func browserFile(name string) bool {
	if !safeFilename(name) {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip", ".7z", ".rar", ".tgz", ".gz", ".zst", ".bz2", ".xz", ".tar", ".lz4", ".pdf", ".epub",
		".mp3", ".mp4", ".m4a", ".ogg", ".webm", ".wav", ".flac", ".mkv", ".avi", ".mov", ".jpg", ".jpeg",
		".png", ".gif", ".webp", ".tif", ".tiff", ".csv", ".tsv", ".parquet", ".h5", ".hdf5", ".npy", ".npz", ".safetensors", ".gguf":
		return true
	}
	return false
}
func (n nativeRequest) check(u *url.URL, name string) error {
	if !validateDownload(u) || !browserFile(name) || n.ExpectedBytes < 0 {
		return errors.New("汇流只接收支持的公共文件直链")
	}
	if n.Automatic && (n.ExpectedBytes <= 8<<20 || u.Scheme != "https" || u.RawQuery != "" || u.ForceQuery || n.Filename == "") {
		return errors.New("此下载请使用浏览器原有流程")
	}
	return nil
}

type browserTransport struct {
	http.RoundTripper
	auto          bool
	expectedBytes int64
}

func (n nativeRequest) configure(client *http.Client) {
	client.Transport = browserTransport{client.Transport, n.Automatic, n.ExpectedBytes}
	if n.Automatic {
		// The extension opted into this exact non-redirecting HTTPS URL.
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("直链发生了跳转")
		}
	}
}

func (t browserTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	reject := errors.New("浏览器下载不满足条件")
	if !validateDownload(r.URL) || r.Method != "GET" || t.auto && (r.URL.Scheme != "https" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.Header.Get("Range") == "") {
		return nil, reject
	}
	resp, err := t.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return resp, nil
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	blocked := strings.HasPrefix(kind, "text/html") || kind == "application/xhtml+xml" || kind == "application/json" ||
		strings.Contains(kind, "javascript") || strings.Contains(kind, "application/x-ms") || strings.Contains(kind, "svg") ||
		strings.Contains(kind, "application/x-dosexec") || strings.Contains(kind, "executable") || strings.HasPrefix(kind, "application/x-sh")
	// Chromium can report a compressed transfer length. Compare the identity
	// representation's total, not the length of this individual range.
	_, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
	if blocked || t.auto && (resp.StatusCode != 206 || total != strconv.FormatInt(t.expectedBytes, 10)) {
		resp.Body.Close()
		return nil, reject
	}
	return resp, nil
}
func (t browserTransport) CloseIdleConnections() {
	if h, ok := t.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		h.CloseIdleConnections()
	}
}
func readNative(r io.Reader) (nativeRequest, error) {
	var n nativeRequest
	var size uint32
	bad := errors.New("无效的扩展请求")
	if binary.Read(r, binary.NativeEndian, &size) != nil || size < 2 || size > 16384 {
		return n, bad
	}
	payload := make([]byte, int(size))
	if _, err := io.ReadFull(r, payload); err != nil || json.Unmarshal(payload, &n) != nil {
		return n, bad
	}
	return n, nil
}
func serveBrowser(origin string, in io.Reader, out io.Writer) {
	if origin != extensionOrigin {
		return
	}
	req, err := readNative(in)
	answer := nativeError("无效的扩展请求")
	if err == nil {
		answer = browserCommand(req)
	}
	data, _ := json.Marshal(answer)
	if binary.Write(out, binary.NativeEndian, uint32(len(data))) == nil {
		_, _ = out.Write(data)
	}
}
func browserCommand(req nativeRequest) nativeResult {
	if req.Op == "status" {
		return nativeResult{OK: true, Version: version}
	}
	if req.Op != "download" {
		return nativeError("操作不受支持")
	}
	u, err := url.Parse(req.URL)
	if err != nil || !validateDownload(u) {
		return nativeError("请提供公共文件直链")
	}
	name := req.Filename
	if name == "" {
		name = filepath.Base(u.Path)
	}
	if err = req.check(u, name); err != nil {
		return nativeError(err.Error())
	}
	req.Filename = name
	// A separately installed helper is used with an existing system-wide
	// routing setup. A normal portable application uses the current group.
	if standaloneHelper(os.Args[0]) {
		a := newController("", config{})
		defer a.close()
		a.solo = true
		if err := a.requestDownload(req.request(randText(16))); err != nil {
			return nativeError(err.Error())
		}
		a.download.mu.Lock()
		done := a.download.done
		a.download.mu.Unlock()
		<-done
		return req.browserResult(a.download.view())
	}
	access, err := readRuntime(dirForApp())
	if err != nil {
		return nativeError("请先在汇流中选择本机并启动多路加速")
	}
	return req.viaConsole(access.call)
}

func (req nativeRequest) viaConsole(call func(string, any) ([]byte, error)) nativeResult {
	data, err := call("browser-download", req)
	if err != nil {
		return nativeError("本机控制台未接受下载请求")
	}
	var start browserJob
	if json.Unmarshal(data, &start) != nil || !goodID(start.Job) {
		return nativeError("下载请求未获确认")
	}
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		data, err = call("download-status", start)
		var job transferView
		if err != nil || json.Unmarshal(data, &job) != nil || job.ID != start.Job {
			return nativeError("当前下载已结束或应用已退出")
		}
		if !job.Running {
			return req.browserResult(job)
		}
	}
	return nativeError("下载未完成")
}
func (req nativeRequest) browserResult(t transferView) nativeResult {
	_, err := hex.DecodeString(t.SHA256)
	if t.Running || t.State != "已完成" || len(t.SHA256) != 64 || err != nil ||
		!browserFile(t.Name) || t.Name != req.Filename || t.Received <= 0 || t.Received != t.Total ||
		req.ExpectedBytes > 0 && t.Received != req.ExpectedBytes {
		return nativeError("下载未完成，已保留原浏览器任务")
	}
	return nativeResult{OK: true, Name: t.Name, Bytes: t.Received, SHA256: t.SHA256}
}
