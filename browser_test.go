package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const browserTestURL = "https://files.example.com/private-link/archive.zip"

type downloadTransport func(*http.Request) (*http.Response, error)

func (f downloadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNativeMessaging(t *testing.T) {
	frame := func(s string) []byte {
		return append(binary.NativeEndian.AppendUint32(nil, uint32(len(s))), s...)
	}
	status := frame("{\"op\":\"status\"}")
	var out bytes.Buffer
	serveBrowser(extensionOrigin+"other", bytes.NewReader(status), &out)
	if out.Len() != 0 {
		t.Fatal("answered an untrusted origin")
	}
	for _, input := range [][]byte{
		status, nil, status[:3], status[:len(status)-1], frame("!"), frame("[]"),
		binary.NativeEndian.AppendUint32(nil, 16385),
		frame("{\"op\":\"unknown\"}"),
		frame("{\"op\":\"download\",\"url\":\"https://user:private-link@files.example.com/file.zip\"}"),
	} {
		out.Reset()
		serveBrowser(extensionOrigin, bytes.NewReader(input), &out)
		var size uint32
		var reply nativeResult
		if binary.Read(&out, binary.NativeEndian, &size) != nil || int(size) != out.Len() ||
			json.Unmarshal(out.Bytes(), &reply) != nil || strings.Contains(out.String(), "private-link") {
			t.Fatalf("invalid response to %q: %q", input, out.Bytes())
		}
		if bytes.Equal(input, status) {
			if reply != (nativeResult{OK: true, Version: version}) {
				t.Fatal(reply)
			}
		} else if reply.OK || reply.Error == "" {
			t.Fatalf("accepted %q", input)
		}
	}
}

func TestBrowserNamesAndURLs(t *testing.T) {
	for _, name := range []string{"档案 (1).ZIP", "photo.jpeg", "data.tar.gz"} {
		if !browserFile(name) {
			t.Errorf("rejected %q", name)
		}
	}
	for _, name := range []string{"", ".zip", "archive.exe", "a.zip.", "../a.zip", "a\\b.zip",
		"a:b.zip", "NUL.zip", "CoM1.pdf", " a.zip", "a\u202e.zip", "a\n.zip", strings.Repeat("字", 64) + ".zip"} {
		if browserFile(name) {
			t.Errorf("accepted %q", name)
		}
	}
	for _, raw := range []string{"file:///a.zip", "https://127.0.0.1/a.zip", "https://10.0.0.1/a.zip",
		"https://a.local/a.zip", "https://user:pass@a.com/a.zip", "https://a.com:22/a.zip", browserTestURL + "#fragment"} {
		u, err := url.Parse(raw)
		if err == nil && validateDownload(u) {
			t.Errorf("accepted %q", raw)
		}
	}
	n := nativeRequest{Automatic: true, Filename: "archive.zip", ExpectedBytes: 8<<20 + 1}
	for _, raw := range []string{browserTestURL, browserTestURL + "?", browserTestURL + "?s=private-link",
		"http://files.example.com/archive.zip"} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if (n.check(u, n.Filename) == nil) != (raw == browserTestURL) {
			t.Errorf("unexpected decision for %s", raw)
		}
	}
	u, _ := url.Parse(browserTestURL)
	n.ExpectedBytes--
	if n.check(u, n.Filename) == nil {
		t.Fatal("accepted 8 MiB auto download")
	}
}

func TestBrowserRedirects(t *testing.T) {
	for _, tc := range []struct {
		location    string
		auto, allow bool
	}{
		{"https://cdn.example.com/file.zip", false, true},
		{"https://cdn.example.com/file.zip", true, false},
		{"http://cdn.example.com/file.zip", false, false},
		{"https://192.168.1.1/file.zip", false, false},
		{"https://user@cdn.example.com/file.zip", false, false},
	} {
		client := new(controller).fileClient()
		calls := 0
		client.Transport = downloadTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": {tc.location}}, Body: http.NoBody}, nil
			}
			if r.URL.String() != tc.location || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Errorf("redirect exposed request metadata: %v", r)
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})
		nativeRequest{Automatic: tc.auto}.configure(client)
		req, _ := http.NewRequest("GET", browserTestURL, nil)
		req.Header.Set("Range", "bytes=0-0")
		req.Header.Set("Cookie", "secret")
		req.Header.Set("Authorization", "secret")
		resp, err := client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		if (err == nil) != tc.allow || (calls == 2) != tc.allow || calls < 1 {
			t.Errorf("%+v: %d calls, err=%v", tc, calls, err)
		}
	}
}

func TestBrowserReceipt(t *testing.T) {
	n := nativeRequest{Filename: "archive.zip", ExpectedBytes: 10}
	good := transferView{Name: n.Filename, State: "已完成", SHA256: strings.Repeat("af", 32), Total: 10, Received: 10, Message: browserTestURL}
	if got := n.browserResult(good); got != (nativeResult{OK: true, Name: n.Filename, Bytes: 10, SHA256: good.SHA256}) {
		t.Fatal(got)
	}
	for _, mutate := range []func(*transferView){
		func(j *transferView) { j.Running = true }, func(j *transferView) { j.State = "未完成" },
		func(j *transferView) { j.State = "已停止" }, func(j *transferView) { j.Name = "Archive.zip" },
		func(j *transferView) { j.SHA256 = strings.Repeat("z", 64) }, func(j *transferView) { j.SHA256 = "" },
		func(j *transferView) { j.Total = -1 }, func(j *transferView) { j.Received-- }, func(j *transferView) { j.Received++; j.Total++ },
	} {
		job := good
		mutate(&job)
		if got := n.browserResult(job); got.OK || got.Error == "" || strings.Contains(got.Error, "private-link") {
			t.Fatal(got)
		}
	}
}

// Exercise the authenticated handler in memory. No socket is opened.
func downloadAPI(a *controller, path string, payload any) *httptest.ResponseRecorder {
	access := localAccess{Addr: "127.0.0.1:12345", Key: strings.Repeat("k", 64)}
	body, _ := json.Marshal(payload)
	method := "POST"
	if payload == nil {
		method = "GET"
	}
	req := httptest.NewRequest(method, "/api/"+path, bytes.NewReader(body))
	req.Host, req.RemoteAddr = access.Addr, "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+access.Key)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	(&localUI{ctrl: a, access: access}).handle(w, req)
	return w
}

func TestBrowserPollByJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := nativeRequest{Op: "download", URL: browserTestURL, Filename: "archive.zip", ExpectedBytes: 10}
		id := browserJob{Job: randText(16)}
		a := new(controller)
		m := &a.download
		m.job = transferView{ID: id.Job, Name: n.Filename, Running: true}
		polls := 0
		got := n.viaConsole(func(path string, payload any) ([]byte, error) {
			if path == "browser-download" && payload == n {
				return json.Marshal(id)
			}
			polls++
			if path != "download-status" || payload != id || polls > 2 {
				t.Fatalf("unexpected call: %s %+v", path, payload)
			}
			if polls == 2 {
				m.job.Running = false
				m.job.State = "已完成"
				m.job.SHA256 = strings.Repeat("a", 64)
				m.job.Received, m.job.Total = 10, 10
				m.saveReceiptLocked()
				m.job = transferView{ID: randText(16), Running: true, Name: "next.zip"}
			}
			w := downloadAPI(a, path, payload)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			return w.Body.Bytes(), nil
		})
		if !got.OK || got.Name != n.Filename || polls != 2 {
			t.Fatalf("%+v, polls=%d", got, polls)
		}
		if w := downloadAPI(a, "download-status", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "next.zip") {
			t.Fatal(w.Body.String())
		}
		for _, tc := range []struct {
			job  string
			code int
		}{{"", 400}, {"bad", 400}, {randText(16), 404}} {
			w := downloadAPI(a, "download-status", browserJob{Job: tc.job})
			if w.Code != tc.code || strings.Contains(w.Body.String(), ".zip") {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		for _, fail := range []string{"refused", "wrong id", "disconnected", "malformed"} {
			got := n.viaConsole(func(path string, _ any) ([]byte, error) {
				if fail == "refused" {
					return nil, errors.New(browserTestURL)
				}
				if path == "browser-download" {
					return json.Marshal(id)
				}
				switch fail {
				case "wrong id":
					job, _ := m.jobStatus(id.Job)
					job.ID = randText(16)
					return json.Marshal(job)
				case "disconnected":
					return nil, errors.New(browserTestURL)
				default:
					return []byte("!"), nil
				}
			})
			if got.OK || got.Error == "" || strings.Contains(got.Error, "private-link") {
				t.Fatal(fail, got)
			}
		}
	})
}

func TestBrowserConsoleDownload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	a := newController(home, config{})
	defer a.close()
	a.solo = true
	const data = "offline archive"
	a.dial = func(_ context.Context, addr, source string) (net.Conn, error) {
		if addr != "files.example.com:80" || source != "" {
			return nil, fmt.Errorf("unexpected destination %q or source %q", addr, source)
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			server.SetDeadline(time.Now().Add(5 * time.Second))
			r, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				t.Error(err)
				return
			}
			defer r.Body.Close()
			if r.Method != "GET" || r.RequestURI != "/private-link/archive.zip" || r.Header.Get("Range") != "bytes=0-0" {
				t.Errorf("unexpected request: %v", r)
			}
			fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Type: application/zip\r\nContent-Length: %d\r\n\r\n%s", len(data), data)
		}()
		return client, nil
	}
	n := nativeRequest{Op: "download", URL: strings.Replace(browserTestURL, "https:", "http:", 1), Filename: "download (1).zip"}
	got := n.viaConsole(func(path string, payload any) ([]byte, error) {
		w := downloadAPI(a, path, payload)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-link") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes(), nil
	})
	if got != (nativeResult{OK: true, Name: n.Filename, Bytes: int64(len(data)), SHA256: digest(data)}) {
		t.Fatal(got)
	}
	b, err := os.ReadFile(filepath.Join(home, "Downloads", "LinkFlow", n.Filename))
	if err != nil || string(b) != data {
		t.Fatalf("download: %q, %v", b, err)
	}
}
