package main

import (
	"bytes"
	"embed"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Only extension runtime files are ever exported. Tests, tools and local
// configuration must not become part of an unpacked extension.
//
//go:embed browser-extension/manifest.json browser-extension/icon*.png browser-extension/popup.html browser-extension/popup.css browser-extension/background.js browser-extension/native.js browser-extension/policy.js browser-extension/popup.js browser-extension/transfers.js
var extensionFiles embed.FS

func standaloneHelper(path string) bool {
	return runtime.GOOS == "windows" && strings.EqualFold(filepath.Base(path), "LinkFlowDownload.exe")
}
func unpackExtension(root string) (string, error) {
	dest := filepath.Join(root, "browser-extension-"+version)
	entries, err := extensionFiles.ReadDir("browser-extension")
	if err != nil {
		return "", err
	}
	conflict := errors.New("本机扩展目录已有不同文件，未覆盖")
	info, err := os.Lstat(dest)
	exists := err == nil
	if exists {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", conflict
		}
		files, e := os.ReadDir(dest)
		if e != nil || len(files) != len(entries) {
			return "", conflict
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	stage := ""
	if !exists {
		stage, err = os.MkdirTemp(root, ".linkflow-addon-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(stage)
	}
	for _, file := range entries {
		name := file.Name()
		payload, err := extensionFiles.ReadFile("browser-extension/" + name)
		if err != nil {
			return "", err
		}
		if exists {
			f := filepath.Join(dest, name)
			st, err := os.Lstat(f)
			if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(payload)) {
				return "", conflict
			}
			if data, err := os.ReadFile(f); err != nil || !bytes.Equal(payload, data) {
				return "", conflict
			}
		} else if err = os.WriteFile(filepath.Join(stage, name), payload, 0600); err != nil {
			return "", err
		}
	}
	if !exists {
		if err = os.Rename(stage, dest); err != nil {
			return "", err
		}
	}
	return dest, nil
}
func (a *controller) browserSetup(which string, remove bool) (string, error) {
	if a.legacy != nil || a.solo || runtime.GOOS == "android" {
		return "", errors.New("请在独立设备组的桌面应用中设置浏览器")
	}
	if _, err := browserDirectory(which); err != nil {
		return "", err
	}
	if a.dir != dirForApp() || os.Getenv("LINKFLOW_HOME") != "" {
		return "", errors.New("浏览器组件使用默认应用目录，请在默认目录的汇流中设置")
	}
	a.changes.Lock()
	defer a.changes.Unlock()
	if remove {
		return "", configureBrowser(which, true)
	}
	path, err := unpackExtension(a.dir)
	if err != nil {
		return "", errors.New("无法创建本机扩展目录，请检查写入权限或已有文件")
	}
	if err = configureBrowser(which, false); err != nil {
		return "", err
	}
	return path, nil
}
