package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

func init() {
	installDesktop = installWindows
	// The old process still holds the configuration lock until its shutdown
	// hooks finish. Wait before attempting the normal single-instance startup.
	if parent := os.Getenv("LINKFLOW_UPDATE_PARENT"); parent != "" {
		os.Unsetenv("LINKFLOW_UPDATE_PARENT")
		id, err := strconv.ParseUint(parent, 10, 32)
		if err == nil {
			if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(id)); err == nil {
				windows.WaitForSingleObject(h, 30000)
				windows.CloseHandle(h)
			}
		}
	}
}

func stageWindows(file, stage string, s updateInfo) error {
	bad := errors.New("更新包已改变或不完整，请重新下载")
	f, err := os.Open(file)
	if err != nil {
		return bad
	}
	defer f.Close()
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(f, s.Total+1)); err != nil || n != s.Total || hex.EncodeToString(h.Sum(nil)) != s.SHA256 {
		return bad
	}
	z, err := zip.NewReader(f, s.Total)
	if err != nil {
		return bad
	}
	for _, name := range []string{"LinkFlow.exe", "linkflow-cli.exe"} {
		entry, err := z.Open("LinkFlow/" + name)
		if err != nil {
			return bad
		}
		out, err := os.OpenFile(filepath.Join(stage, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if err != nil {
			entry.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(entry, 128<<20))
		entry.Close()
		closeErr := out.Close()
		if err != nil || closeErr != nil || n < 2 || n >= 128<<20 {
			return bad
		}
	}
	return nil
}

func installWindows(ui *localUI, s updateInfo) error {
	exe, err := os.Executable()
	if err != nil || (!strings.EqualFold(filepath.Base(exe), "LinkFlow.exe") && !strings.EqualFold(filepath.Base(exe), "linkflow-cli.exe")) {
		return errors.New("请使用正式版原文件名启动汇流后安装更新")
	}
	root := filepath.Dir(exe)
	dir, _ := updateDirectory(ui.ctrl)
	stage, err := os.MkdirTemp(root, ".linkflow-update-")
	if err != nil {
		return errors.New("无法写入应用目录，请将便携版放在有写入权限的文件夹")
	}
	defer os.RemoveAll(stage)
	if err := stageWindows(filepath.Join(dir, s.File), stage, s); err != nil {
		return err
	}
	// Rename the old images without overwriting a mapped executable. Keep
	// the original paths for the tray shortcut, browser and firewall rules.
	type movedFile struct {
		path, backup string
		installed    bool
	}
	var moved []*movedFile
	committed := false
	defer func() {
		for i := len(moved) - 1; i >= 0; i-- {
			m := moved[i]
			if committed {
				if m.backup != "" {
					os.Remove(m.backup)
				}
				continue
			}
			if m.installed {
				os.Remove(m.path)
			}
			if m.backup != "" {
				os.Rename(m.backup, m.path)
			}
		}
	}()
	for _, name := range []string{"linkflow-cli.exe", "LinkFlow.exe"} {
		path := filepath.Join(root, name)
		m := &movedFile{path: path}
		if info, err := os.Lstat(path); !os.IsNotExist(err) {
			backup := path + ".previous"
			if err != nil || !info.Mode().IsRegular() || os.Rename(path, backup) != nil {
				return errors.New("无法替换程序，请关闭其他汇流实例后重试")
			}
			m.backup = backup
		}
		moved = append(moved, m)
		if err := os.Rename(filepath.Join(stage, name), path); err != nil {
			return errors.New("无法写入新版程序，请检查目录权限")
		}
		m.installed = true
	}
	if err := ui.ctrl.prepareQuit(); err != nil {
		return err
	}
	args := []string{}
	for _, arg := range os.Args[1:] {
		if arg != "-tray" && arg != "--tray" {
			args = append(args, arg)
		}
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "LINKFLOW_UPDATE_PARENT="+strconv.Itoa(os.Getpid()))
	hideProcess(cmd)
	if err := cmd.Start(); err != nil {
		ui.ctrl.mu.Lock()
		ui.ctrl.quitting = false
		ui.ctrl.mu.Unlock()
		return errors.New("无法启动新版，已尝试恢复原程序")
	}
	committed = true
	cmd.Process.Release()
	return nil
}
