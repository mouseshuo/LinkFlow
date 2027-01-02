//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() { systemTransferMeter = trackWindowsDownloads }

var openMapping = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenFileMappingW")
var channelIDs = [5]string{"system0", "system1", "system2", "system3", "system4"}

type windowsTotals struct {
	stamp, epoch int64
	bytes        [5]int64
}

// Only request read access to the current user's fixed, non-command channel.
// No access to the protected logs or the network controller is required.
func readWindowsTotals() (windowsTotals, bool) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return windowsTotals{}, false
	}
	suffix := "LinkFlow.Traffic.1." + user.User.Sid.String()
	for _, ns := range []string{"Global\\", "Local\\"} {
		name, err := windows.UTF16PtrFromString(ns + suffix)
		if err != nil {
			continue
		}
		handle, _, _ := openMapping.Call(windows.FILE_MAP_READ, 0, uintptr(unsafe.Pointer(name)))
		runtime.KeepAlive(name)
		if handle == 0 {
			continue
		}
		totals, ok := mappedTotals(windows.Handle(handle))
		windows.CloseHandle(windows.Handle(handle))
		if ok {
			return totals, true
		}
	}
	return windowsTotals{}, false
}
func mappedTotals(handle windows.Handle) (windowsTotals, bool) {
	const size = 96
	addr, err := windows.MapViewOfFile(handle, windows.FILE_MAP_READ, 0, 0, size)
	if err != nil {
		return windowsTotals{}, false
	}
	defer windows.UnmapViewOfFile(addr)
	// Read the shared sequence before and after copying the frame. Use the
	// native copy routine so the mapping never becomes a Go heap pointer.
	move := windows.NewLazySystemDLL("ntdll.dll").NewProc("RtlMoveMemory")
	var local [size]byte
	var seq, end uint32
	for attempt := 0; attempt < 5; attempt++ {
		move.Call(uintptr(unsafe.Pointer(&seq)), addr, 4)
		if seq == 0 || seq&1 != 0 {
			continue
		}
		move.Call(uintptr(unsafe.Pointer(&local[0])), addr, size)
		move.Call(uintptr(unsafe.Pointer(&end)), addr, 4)
		le := binary.LittleEndian
		if seq != end || seq != le.Uint32(local[:4]) {
			continue
		}
		if le.Uint32(local[4:]) != 0x31464c54 || le.Uint32(local[64:]) != 1 || le.Uint32(local[72:]) != 1 {
			break
		}
		out := windowsTotals{stamp: int64(le.Uint64(local[8:])), epoch: int64(le.Uint64(local[16:]))}
		now := time.Now().UnixMilli()
		if out.stamp < now-3500 || out.stamp > now+500 {
			break
		}
		for i := range out.bytes {
			out.bytes[i] = int64(le.Uint64(local[24+i*8:]))
			if out.bytes[i] < 0 {
				return windowsTotals{}, false
			}
		}
		return out, true
	}
	return windowsTotals{}, false
}
func trackWindowsDownloads(ctx context.Context, m *transferTotals) func() {
	initial, ok := readWindowsTotals()
	if !ok {
		return nil
	}
	m.Lock()
	for i, label := range channelIDs {
		if m.names[label] == "" {
			m.names[label] = "出口 " + strconv.Itoa(i+1)
		}
	}
	m.Unlock()
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(370 * time.Millisecond)
		defer ticker.Stop()
		update := func() int64 {
			latest, ok := readWindowsTotals()
			if !ok || latest.epoch != initial.epoch {
				return 0
			}
			for n, label := range channelIDs {
				if latest.bytes[n] >= initial.bytes[n] {
					m.counter(label).Store(latest.bytes[n] - initial.bytes[n])
				}
			}
			return latest.stamp
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				at := time.Now().UnixMilli()
				for i := 0; i < 14; i++ {
					if update() >= at {
						return
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
				return
			case <-ticker.C:
				update()
			}
		}
	}()
	return func() { close(done); <-finished }
}
