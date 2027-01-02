package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseSelection(t *testing.T) {
	var r githubRelease
	if err := json.Unmarshal([]byte(`{"tag_name":"v3.10.0","assets":[{"name":"LinkFlow-Android.apk","size":3,"digest":"sha256:`+digest("abc")+`"}]}`), &r); err != nil {
		t.Fatal(err)
	}
	s, err := r.selectUpdate("3.9.9", "android", "arm64")
	if err != nil || s.Phase != "available" || s.SHA256 != digest("abc") {
		t.Fatal(s, err)
	}
	for _, v := range []string{"3.10.0", "4.0.0"} {
		if a, e := r.selectUpdate(v, "android", "arm64"); e != nil || a.Phase != "current" {
			t.Fatal(a, e)
		}
	}
	if _, err = r.selectUpdate("3.9.0", "windows", "amd64"); err == nil {
		t.Fatal("wrong platform")
	}
	for _, bad := range []string{"v3.10", "v3.10.0-beta", "v3.010.0", "v3.10.0/../x", "3.10.0", "v3.10.-1"} {
		r.Tag = bad
		if _, err = r.selectUpdate("3.9.0", "android", "arm64"); err == nil {
			t.Fatal(bad)
		}
	}
	r.Tag = "v3.10.0"
	r.Assets[0].Digest = ""
	if _, err = r.selectUpdate("3.9.0", "android", "arm64"); err == nil {
		t.Fatal("missing digest")
	}
}

func TestCheckedUpdateStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updates")
	s := updateInfo{File: "LinkFlow-Android.apk", Total: 3, SHA256: digest("abc")}
	var n int
	if err := storeUpdate(dir, s, strings.NewReader("abc"), func(size int) { n += size }); err != nil || n != 3 {
		t.Fatal(err, n)
	}
	for _, bad := range []string{"ab", "abcX", "xxx"} {
		if err := storeUpdate(dir, s, strings.NewReader(bad), func(int) {}); err == nil {
			t.Fatal("accepted corrupt package")
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(err, files)
	}
	if b, err := os.ReadFile(filepath.Join(dir, s.File)); err != nil || string(b) != "abc" {
		t.Fatal("replaced verified update")
	}
}

func TestUpdateLocalOnly(t *testing.T) {
	c := testApp(t, "Office")
	ui, err := newUI(c)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.close()
	if _, err := ui.access.call("system/update/check", struct{}{}); err == nil {
		t.Fatal("system update accepted")
	}
	if _, err := ui.access.call("update/install", struct{}{}); err == nil {
		t.Fatal("unverified install")
	}
	if _, err := ui.access.call("update/download", struct{}{}); err == nil {
		t.Fatal("unchecked download")
	}
	if _, err := ui.access.call("update/status", nil); err != nil {
		t.Fatal(err)
	}
}
