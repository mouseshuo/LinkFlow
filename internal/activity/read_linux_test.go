//go:build linux && !android

package activity

import (
	"encoding/binary"
	"os"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLinuxLinkDump(t *testing.T) {
	root := t.TempDir() + "/"
	if err := os.MkdirAll(root+"nic/device", 0700); err != nil {
		t.Fatal(err)
	}
	order := binary.NativeEndian
	record := func(name string, flags, parent uint32, statsLen int) syscall.NetlinkMessage {
		data := make([]byte, unix.SizeofIfInfomsg)
		order.PutUint16(data[2:], unix.ARPHRD_ETHER)
		order.PutUint32(data[4:], 7)
		order.PutUint32(data[8:], flags)
		add := func(kind uint16, value []byte) {
			attr := make([]byte, (len(value)+7)&^3)
			order.PutUint16(attr, uint16(len(value)+4))
			order.PutUint16(attr[2:], kind)
			copy(attr[4:], value)
			data = append(data, attr...)
		}
		stats := make([]byte, 32)
		order.PutUint64(stats[16:], 1<<39)
		order.PutUint64(stats[24:], 600)
		add(unix.IFLA_IFNAME, append([]byte(name), 0))
		add(unix.IFLA_LINK, order.AppendUint32(nil, parent))
		add(unix.IFLA_CARRIER_CHANGES, order.AppendUint32(nil, 3))
		add(unix.IFLA_STATS64, stats[:statsLen])
		return syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: unix.RTM_NEWLINK}, Data: data}
	}
	const up = unix.IFF_UP | unix.IFF_RUNNING | unix.IFF_LOWER_UP
	nic := record("nic", up, 0, 32)
	done := syscall.NetlinkMessage{Header: syscall.NlMsghdr{Type: unix.NLMSG_DONE}}
	got := linuxLinks([]syscall.NetlinkMessage{
		record("soft", up, 0, 32), record("nic", up|unix.IFF_LOOPBACK, 0, 32),
		record("nic", up&^unix.IFF_LOWER_UP, 0, 32), record("nic", up, 2, 32), nic, done,
	}, root)
	if len(got) != 1 || got[0] != (link{7, 3, 1 << 39, 600}) {
		t.Fatalf("filtered dump = %+v", got)
	}
	interrupted := done
	interrupted.Header.Flags = unix.NLM_F_DUMP_INTR
	for _, dump := range [][]syscall.NetlinkMessage{
		{nic}, {nic, interrupted}, {nic, record("nic", up, 0, 16), done},
		{nic, record("..", up, 0, 32), done},
	} {
		if linuxLinks(dump, root) != nil {
			t.Fatal("accepted incomplete or malformed link dump")
		}
	}
}
