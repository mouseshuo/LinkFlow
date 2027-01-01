package main

import (
	"errors"
	"runtime"
	"time"
)

type input interface {
	name() string
	start() error
	renew() error
	stop() error
}
type plainInput struct{}

func (plainInput) name() string { return "manual" }
func (plainInput) start() error { return nil }
func (plainInput) renew() error { return nil }
func (plainInput) stop() error  { return nil }

var gatewayInterface string

func inputSupported(name string) bool {
	return name == "manual" || name == "clash" && (runtime.GOOS == "windows" || runtime.GOOS == "darwin") ||
		name == "router" && runtime.GOOS == "linux" && gatewayInterface != ""
}

const restoreMessage = "临时网络规则尚未恢复，汇流正在重试。请保持接入程序运行，或在该程序中重新应用原配置。"

// A positive grant is held until the old receiver acknowledges removal.
// A grant can be in flight even before the first Active=true message.
func (a *controller) releasedLocked(except string) bool {
	if except != a.cfg.Local.ID && (a.applied || a.changing || a.restorePending) {
		return false
	}
	for id, p := range a.peers {
		if id != except && p.lease {
			return false
		}
	}
	return true
}
func (a *controller) desiredLocked() bool {
	if a.ctx.Err() != nil || a.quitting || a.legacy != nil {
		return false
	}
	if a.cfg.Parent == nil {
		return a.mode != "off" && a.target == a.cfg.Local.ID && a.pending == "" && a.releasedLocked(a.cfg.Local.ID)
	}
	return a.memberWant && a.parent != nil && !a.parent.session.IsClosed() && time.Since(a.parentSeen) < 12*time.Second
}
func (a *controller) queueInput(want bool) {
	a.mu.Lock()
	if a.cfg.Parent != nil {
		if !want && a.memberWant {
			a.detachFlowsLocked()
		}
		a.memberWant = want
	}
	a.mu.Unlock()
	select {
	case a.inputWake <- struct{}{}:
	default:
	}
}
func (a *controller) inputWorker() {
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-a.inputWake:
			a.refreshInput(true)
		}
	}
}

// Do not hold the controller lock over OS calls. Some profile checks take
// longer than a heartbeat lease. Check the latest grant again after them.
func (a *controller) refreshInput(allow bool) {
	a.changes.Lock()
	defer a.changes.Unlock()
	a.mu.Lock()
	if a.ctx.Err() != nil || a.quitting {
		a.mu.Unlock()
		return
	}
	backend, was, profile := a.cfg.Backend, a.applied, a.network
	want := allow && a.desiredLocked()
	retry := a.restorePending
	replacing := profile.name() != backend
	a.changing = want != was || retry || replacing
	a.mu.Unlock()
	var err error
	var dirty bool
	stop := func() error {
		e := profile.stop()
		dirty = e != nil
		if dirty {
			return errors.New(restoreMessage)
		}
		return nil
	}
	if retry || replacing {
		err = stop()
		was = false
	}
	if replacing && err == nil {
		var next input
		next, err = newInput(a, backend)
		if err == nil {
			profile = next
			a.network = profile
			err = stop() // clean up a previous interrupted run
		}
	}
	if err == nil {
		switch {
		case !want:
			if was {
				err = stop()
			}
		case !was:
			err = profile.start()
		default:
			err = profile.renew()
		}
	}
	a.mu.Lock()
	if want && (!allow || !a.desiredLocked() || backend != a.cfg.Backend || err != nil) {
		want = false
		a.changing = true
		a.mu.Unlock()
		if !dirty {
			if cleanup := stop(); cleanup != nil {
				err = cleanup
			}
		}
		a.mu.Lock()
	}
	defer a.mu.Unlock()
	old, oldIssue := a.applied, a.issue
	a.applied = want && err == nil
	a.changing = false
	a.restorePending = dirty
	if !a.applied {
		a.gatewayAck = ""
	}
	if err != nil {
		if err.Error() != a.issue {
			a.eventLocked("异常", err.Error())
		}
		a.issue = err.Error()
		if a.cfg.Parent == nil && a.target == a.cfg.Local.ID && a.pending == "" && a.mode != "off" {
			a.fallbackLocked("接入失败，加速已暂停。")
		}
	} else if retry || want || old || backend == "manual" || replacing {
		a.issue = ""
		if retry {
			a.eventLocked("网络", "已恢复原网络规则。")
		}
	}
	if old != a.applied || oldIssue != a.issue || retry != dirty {
		a.notify()
	}
}
