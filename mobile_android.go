//go:build android && cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
)

type androidCore struct {
	c      *controller
	ui     *localUI
	proxy  net.Listener
	unlock func()
}

var phone struct {
	sync.Mutex
	current *androidCore
}

func androidLink(home string) string {
	phone.Lock()
	defer phone.Unlock()
	if phone.current == nil {
		if !filepath.IsAbs(home) || ensureDir(home) != nil {
			return "ERROR 无法创建应用私有目录"
		}
		unlock, err := lockInstance(home)
		if err != nil {
			return "ERROR 本机服务已在运行"
		}
		cfg, err := readConfig(home, "", 0)
		if err != nil {
			unlock()
			return "ERROR 设备设置不可用"
		}
		c := newController(home, cfg)
		proxy, err := c.startAndroidProxy()
		if err != nil {
			c.close()
			unlock()
			return "ERROR " + err.Error()
		}
		if err = c.run(); err != nil {
			proxy.Close()
			c.close()
			unlock()
			return "ERROR 无法启动本机服务"
		}
		u, err := newUI(c)
		if err != nil {
			proxy.Close()
			c.close()
			unlock()
			return "ERROR 无法启动控制台"
		}
		p := &androidCore{c, u, proxy, unlock}
		phone.current = p
		go func() {
			<-u.quit
			phone.Lock()
			defer phone.Unlock()
			if phone.current == p {
				p.closeLocked()
			}
		}()
	}
	u := phone.current.ui
	return "http://" + u.access.Addr + "/#" + u.issue()
}
func (p *androidCore) closeLocked() {
	p.ui.requestStop()
	p.proxy.Close()
	p.c.close()
	p.ui.close()
	p.unlock()
	phone.current = nil
}

//export LinkFlowStart
func LinkFlowStart(path *C.char) *C.char {
	return C.CString(androidLink(C.GoString(path)))
}

//export LinkFlowStop
func LinkFlowStop() {
	phone.Lock()
	defer phone.Unlock()
	if phone.current != nil {
		phone.current.closeLocked()
	}
}

//export LinkFlowNetworks
func LinkFlowNetworks(raw *C.char) {
	var list []networkCard
	if json.Unmarshal([]byte(C.GoString(raw)), &list) != nil {
		return
	}
	valid := []networkCard{}
	for _, v := range list {
		ip, err := netip.ParseAddr(v.Address)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || len(v.Name) > 80 || strings.ContainsAny(v.Name, "\r\n") {
			continue
		}
		valid = append(valid, networkCard{v.Name, ip.String(), privateIP(ip)})
	}
	mobileCards.Store(&valid)
}
