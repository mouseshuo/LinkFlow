package main

import (
	"errors"
	"net/url"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var uiDLL = windows.NewLazySystemDLL("user32.dll")
var notifyIcon = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
var trayProc = syscall.NewCallback(trayMessage)
var trayRequests = make(chan uintptr, 4)

func init()                   { startTray = windowsTray }
func winstr(s string) *uint16 { v, _ := windows.UTF16PtrFromString(s); return v }
func wcall(proc string, args ...uintptr) uintptr {
	ret, _, _ := uiDLL.NewProc(proc).Call(args...)
	return ret
}

// Associate Edge's app window with this particular loopback service, even
// when another configuration or a standalone download is open at the same time.
func appWindow(prop *uint16) uintptr {
	class := winstr("Chrome_WidgetWin_1")
	defer runtime.KeepAlive(class)
	var h uintptr
	for {
		h = wcall("FindWindowExW", 0, h, uintptr(unsafe.Pointer(class)), 0)
		if h == 0 || wcall("GetPropW", h, uintptr(unsafe.Pointer(prop))) == 1 {
			return h
		}
	}
}

func showApp(link string) error {
	u, err := url.Parse(link)
	if err != nil || u.Port() == "" {
		return errors.New("本机控制台地址无效")
	}
	name := "LinkFlow.UI." + u.Port()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	lock, err := windows.CreateMutex(nil, false, winstr("Local\\"+name))
	if lock == 0 {
		return err
	}
	defer windows.CloseHandle(lock)
	wait, err := windows.WaitForSingleObject(lock, 8000)
	if err != nil {
		return err
	}
	if wait != 0 && wait != 0x80 {
		return errors.New("窗口仍在启动，请稍后重试")
	}
	defer windows.ReleaseMutex(lock)
	prop := winstr(name)
	defer runtime.KeepAlive(prop)
	if h := appWindow(prop); h != 0 {
		if wcall("IsIconic", h) != 0 {
			wcall("ShowWindowAsync", h, 9)
		}
		wcall("SetForegroundWindow", h)
		return nil
	}
	if err := launchDesktopWindow(link); err != nil {
		return err
	}
	title := winstr("汇流 LinkFlow · " + u.Port())
	class := winstr("Chrome_WidgetWin_1")
	defer runtime.KeepAlive(title)
	defer runtime.KeepAlive(class)
	for n := 0; n < 100; n++ {
		h := wcall("FindWindowW", uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
		if h != 0 {
			wcall("SetPropW", h, uintptr(unsafe.Pointer(prop)), 1)
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	return nil
}

type trayData struct {
	Size               uint32
	Window             uintptr
	ID, Flags, Message uint32
	Icon               uintptr
	Tip                [128]uint16
	State, Mask        uint32
	Info               [256]uint16
	Timeout            uint32
	Title              [64]uint16
	InfoFlags          uint32
	GUID               [16]byte
	Balloon            uintptr
}
type trayMSG struct {
	Hwnd     uintptr
	Message  uint32
	W, L     uintptr
	Time     uint32
	X, Y     int32
	Reserved uint32
}

const trayEvent = 0x8001

func trayMessage(h, msg, w, l uintptr) uintptr {
	switch msg {
	case trayEvent:
		var action uintptr
		switch l {
		case 0x202:
			action = 1
		case 0x205:
			menu := wcall("CreatePopupMenu")
			if menu == 0 {
				return 0
			}
			defer wcall("DestroyMenu", menu)
			for i, text := range []string{"打开汇流 LinkFlow", "退出汇流控制台"} {
				label := winstr(text)
				wcall("AppendMenuW", menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(label)))
				runtime.KeepAlive(label)
			}
			var pos [2]int32
			wcall("GetCursorPos", uintptr(unsafe.Pointer(&pos)))
			wcall("SetForegroundWindow", h)
			action = wcall("TrackPopupMenu", menu, 0x102, uintptr(pos[0]), uintptr(pos[1]), 0, h, 0)
			wcall("PostMessageW", h, 0, 0, 0)
		}
		if action != 0 {
			select {
			case trayRequests <- action:
			default:
			}
		}
		return 0
	case 0x10:
		wcall("PostQuitMessage", 0)
		return 0
	}
	return wcall("DefWindowProcW", h, msg, w, l)
}

func windowsTray(u *localUI) func() {
	created := make(chan uintptr, 1)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		class := winstr("STATIC")
		h := wcall("CreateWindowExW", 0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		runtime.KeepAlive(class)
		if h == 0 {
			created <- 0
			return
		}
		defer wcall("DestroyWindow", h)
		wcall("SetWindowLongPtrW", h, ^uintptr(3), trayProc)
		path, _ := os.Executable()
		exe, _ := windows.UTF16PtrFromString(path)
		var ico uintptr
		windows.NewLazySystemDLL("shell32.dll").NewProc("ExtractIconExW").Call(uintptr(unsafe.Pointer(exe)), 0, 0, uintptr(unsafe.Pointer(&ico)), 1)
		runtime.KeepAlive(exe)
		if ico != 0 {
			defer wcall("DestroyIcon", ico)
		} else {
			ico = wcall("LoadIconW", 0, 32512)
		}
		info := trayData{Window: h, ID: 1, Flags: 7, Message: trayEvent, Icon: ico}
		info.Size = uint32(unsafe.Sizeof(info))
		copy(info.Tip[:], syscall.StringToUTF16("汇流 LinkFlow"))
		notifyIcon.Call(0, uintptr(unsafe.Pointer(&info)))
		defer notifyIcon.Call(2, uintptr(unsafe.Pointer(&info)))
		restart := winstr("TaskbarCreated")
		taskbar := wcall("RegisterWindowMessageW", uintptr(unsafe.Pointer(restart)))
		runtime.KeepAlive(restart)
		created <- h
		var msg trayMSG
		for int32(wcall("GetMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0)) > 0 {
			if taskbar != 0 && uintptr(msg.Message) == taskbar {
				notifyIcon.Call(0, uintptr(unsafe.Pointer(&info)))
			}
			wcall("DispatchMessageW", uintptr(unsafe.Pointer(&msg)))
		}
		runtime.KeepAlive(&info)
	}()
	h := <-created
	go func() {
		for {
			select {
			case <-done:
				return
			case id := <-trayRequests:
				if id == 2 {
					if u.ctrl.download.view().Running || u.ctrl.desktop != nil && u.ctrl.desktop.engine.download.view().Running {
						alertError("请先完成或取消正在进行的下载。")
						continue
					}
					if err := u.ctrl.prepareQuit(); err != nil {
						alertError(err.Error())
						continue
					}
					u.requestStop()
					return
				}
				if err := clientCLI(u.access, []string{"open"}); err != nil {
					alertError(err.Error())
				}
			}
		}
	}()
	return func() {
		if h != 0 {
			wcall("PostMessageW", h, 0x10, 0, 0)
		}
		<-done
	}
}
