package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestUnpackBrowserBundle(t *testing.T) {
	dir := t.TempDir()
	dest, err := unpackExtension(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d, e := unpackExtension(dir); e != nil || d != dest {
		t.Fatal("repeated setup failed", e)
	}
	files, e := os.ReadDir(dest)
	if e != nil || len(files) != 12 {
		t.Fatal("unexpected bundle files", files, e)
	}
	var manifest struct{ Key string }
	raw, err := os.ReadFile(filepath.Join(dest, "manifest.json"))
	if err != nil || json.Unmarshal(raw, &manifest) != nil {
		t.Fatal("manifest unavailable")
	}
	der, e := base64.StdEncoding.DecodeString(manifest.Key)
	if e != nil || len(der) == 0 {
		t.Fatal("unreadable public key")
	}
	hash := sha256.Sum256(der)
	id := ""
	for _, b := range hash[:16] {
		id += string([]byte{'a' + b/16, 'a' + b%16})
	}
	if extensionOrigin != "chrome-extension://"+id+"/" {
		t.Fatal("native host registration does not match extension")
	}
	userfile := filepath.Join(dest, "popup.js")
	if os.WriteFile(userfile, []byte("customized"), 0600) != nil {
		t.Fatal("could not prepare modified file")
	}
	if _, err := unpackExtension(dir); err == nil {
		t.Fatal("overwrote existing files")
	}
	if b, _ := os.ReadFile(userfile); string(b) != "customized" {
		t.Fatal("user file changed")
	}
}
func TestDownloadRequiresActiveLane(t *testing.T) {
	s := snapshot{Target: "host", LocalID: "host", Online: true, Enabled: true, Mode: "pool", Devices: []device{{identity: identity{ID: "host"}, Online: true, Ready: true, Active: true}}}
	if canDownload(s) {
		t.Fatal("unavailable exits")
	}
	s.Lanes = []laneView{{Available: true}}
	if !canDownload(s) {
		t.Fatal("ready but blocked")
	}
	s.Busy = true
	if canDownload(s) {
		t.Fatal("handoff not finished")
	}
	s.Busy = false
	s.Devices[0].Active = false
	if canDownload(s) {
		t.Fatal("redirector not ready")
	}
}
