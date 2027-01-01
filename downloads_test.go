package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDownloadReceiptBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var m transferManager
		first := randText(16)
		m.job = transferView{ID: first, State: "已完成"}
		m.saveReceiptLocked()
		for range receiptLimit {
			m.job = transferView{ID: randText(16), State: "未完成"}
			m.saveReceiptLocked()
		}
		if _, ok := m.jobStatus(first); ok || len(m.receipts) != receiptLimit {
			t.Fatal("oldest entry was not evicted")
		}
		time.Sleep(receiptTTL - time.Nanosecond)
		if got, ok := m.jobStatus(m.job.ID); !ok || !reflect.DeepEqual(got, m.job) {
			t.Fatal("missing receipt before expiry")
		}
		time.Sleep(time.Nanosecond)
		if _, ok := m.jobStatus(m.job.ID); ok || len(m.receipts) != 0 {
			t.Fatal("expired receipts still available")
		}
	})
}

func waitDownload(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for transfer")
	}
}

func TestDownloadFiles(t *testing.T) {
	dir := t.TempDir()
	a := &controller{ctx: t.Context()}
	m := &a.download
	const contents = "archive\x00bytes"
	const original = "existing file"
	var jobs []transferView

	for _, tc := range []struct{ name, state string }{
		{"success", "已完成"}, {"changed", "未完成"}, {"racing", "未完成"},
		{"cancelled", "已停止"}, {"network", "未完成"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := nativeRequest{Filename: tc.name + ".zip", URL: browserTestURL, ExpectedBytes: int64(len(contents)), Workers: 1}
			if tc.name == "changed" {
				n.ExpectedBytes++
			}
			req := n.request(randText(16))
			dst := filepath.Join(dir, n.Filename)
			started := make(chan struct{}, 1)
			client := &http.Client{Transport: downloadTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != browserTestURL || r.Header.Get("Accept-Encoding") != "identity" {
					t.Errorf("unexpected request %v", r)
				}
				switch tc.name {
				case "network":
					return nil, errors.New(browserTestURL)
				case "cancelled":
					started <- struct{}{}
					<-r.Context().Done()
					return nil, r.Context().Err()
				case "racing":
					if err := os.WriteFile(dst, []byte(original), 0600); err != nil {
						t.Error(err)
					}
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(contents)), ContentLength: int64(len(contents))}, nil
			})}
			n.configure(client)
			if err := a.startFile(req, n.URL, dir, client); err != nil {
				t.Fatal(err)
			}
			if tc.name == "cancelled" {
				waitDownload(t, started)
				if current, ok := m.jobStatus(req.job); !ok || !current.Running {
					t.Fatal("missing running job")
				}
				if err := a.startFile(req, n.URL, dir, client); err == nil {
					t.Fatal("overlapping transfer accepted")
				}
				waitDownload(t, m.cancelJob())
			} else {
				waitDownload(t, m.done)
			}
			view := m.view()
			jobs = append(jobs, view)
			if view.ID != req.job || view.Running || view.State != tc.state || view.Rate != 0 || view.Name != n.Filename {
				t.Fatalf("terminal state: %+v", view)
			}
			result := n.browserResult(view)
			encoded, _ := json.Marshal([]any{view, result})
			if strings.Contains(string(encoded), "private-link") || strings.Contains(string(encoded), "files.example.com") {
				t.Fatalf("link disclosed: %s", encoded)
			}
			data, err := os.ReadFile(dst)
			if tc.name == "success" {
				if err != nil || string(data) != contents || !result.OK || result.SHA256 != digest(contents) || result.Bytes != n.ExpectedBytes {
					t.Fatalf("bad file or receipt: %+v, %v", result, err)
				}
				if err := a.startFile(req, n.URL, dir, client); err == nil {
					t.Fatal("accepted existing destination")
				}
				return
			}
			if result.OK || result.Error == "" || view.SHA256 != "" {
				t.Fatalf("unexpected success: %+v", result)
			}
			if tc.name == "racing" {
				if err != nil || string(data) != original {
					t.Fatal("concurrent file was replaced")
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("failed download published a file: %v", err)
			}
		})
	}
	for _, want := range jobs {
		if got, ok := m.jobStatus(want.ID); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("lost terminal receipt: %+v, got %+v", want, got)
		}
	}
	parts, err := filepath.Glob(filepath.Join(dir, "*.part"))
	if err != nil || len(parts) != 0 {
		t.Fatalf("temporary files left behind: %v, %v", parts, err)
	}
}

func TestDownloadAutomaticRanges(t *testing.T) {
	const size = 8<<20 + 1
	for _, tc := range []struct {
		name   string
		total  int
		mime   string
		status int
		allow  bool
	}{
		{"match", size, "application/zip", 206, true},
		{"compressed length", 2 * size, "application/zip", 206, false},
		{"changed", size - 1, "application/zip", 206, false},
		{"login", size, "text/html", 206, false},
		{"ignored range", size, "application/zip", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: downloadTransport(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: http.NoBody, Header: http.Header{
					"Content-Type": {tc.mime}, "Content-Range": {fmt.Sprintf("bytes 0-0/%d", tc.total)},
				}}, nil
			})}
			nativeRequest{Automatic: true, ExpectedBytes: size}.configure(client)
			req, _ := http.NewRequest("GET", browserTestURL, nil)
			req.Header.Set("Range", "bytes=0-0")
			resp, err := client.Do(req)
			if resp != nil {
				resp.Body.Close()
			}
			if (err == nil) != tc.allow {
				t.Fatalf("unexpected probe result: %v", err)
			}
		})
	}
}
