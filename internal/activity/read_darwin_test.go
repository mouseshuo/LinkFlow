package activity

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDarwinRoutingTable(t *testing.T) {
	record := func(name string, flags uint32) []byte {
		b := make([]byte, unix.SizeofIfMsghdr2+24)
		order := binary.NativeEndian
		order.PutUint16(b, uint16(len(b)))
		b[2], b[3] = unix.RTM_VERSION, unix.RTM_IFINFO2
		order.PutUint32(b[4:], unix.RTA_IFP)
		order.PutUint32(b[8:], flags)
		order.PutUint16(b[12:], 9)
		b[32] = unix.IFT_ETHER
		order.PutUint64(b[96:], 1<<43)
		order.PutUint64(b[104:], 1<<42)
		addr := b[unix.SizeofIfMsghdr2:]
		addr[0], addr[1], addr[5] = byte(len(addr)), unix.AF_LINK, byte(len(name))
		copy(addr[8:], name)
		return b
	}
	const up = unix.IFF_UP | unix.IFF_RUNNING
	carrier := func(name string) (bool, bool) { return name != "en8", name != "en9" }
	var raw []byte
	for _, name := range []string{"awdl0", "llw0", "bridge0", "utun0", "en1a", "en8", "en7"} {
		raw = append(raw, record(name, up)...)
	}
	raw = append(raw, record("en2", unix.IFF_UP)...)
	got := darwinLinks(raw, carrier)
	if len(got) != 1 || got[0] != (link{index: 9, rx: 1 << 43, tx: 1 << 42}) {
		t.Fatalf("filtered routes = %+v", got)
	}
	bad := record("en2", up)
	bad[unix.SizeofIfMsghdr2+5] = 255
	for _, suffix := range [][]byte{{0}, {0, 0, 0, 0}, bad, record("en9", up)} {
		if darwinLinks(append(raw, suffix...), carrier) != nil {
			t.Fatal("accepted malformed routes or unknown carrier state")
		}
	}
}
