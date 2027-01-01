package main

import (
	"errors"
	"golang.org/x/sys/windows/registry"
	"path/filepath"
	"strings"
)

func registerBrowser(which, path string, remove bool) error {
	vendor := map[string]string{"chrome": "Google\\Chrome", "edge": "Microsoft\\Edge", "chromium": "Chromium"}[which]
	if vendor == "" {
		return errors.New("不支持此浏览器")
	}
	name := "Software\\" + vendor + "\\NativeMessagingHosts\\" + nativeName
	root := registry.CURRENT_USER
	k, err := registry.OpenKey(root, name, registry.QUERY_VALUE)
	if err == nil {
		old, _, readErr := k.GetStringValue("")
		info, statErr := k.Stat()
		k.Close()
		if readErr != nil || statErr != nil || !strings.EqualFold(filepath.Clean(old), path) || info.ValueCount != 1 || info.SubKeyCount > 0 {
			return errors.New("当前浏览器已有不同的组件注册，未覆盖")
		}
		if remove {
			return registry.DeleteKey(root, name)
		}
		return nil
	}
	if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	if remove {
		return nil
	}
	k, _, err = registry.CreateKey(root, name, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("", path)
}
