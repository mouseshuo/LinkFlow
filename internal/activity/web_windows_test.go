package activity

import (
	"encoding/binary"
	"testing"
)

func TestWebWindowsTables(t *testing.T) {
	var web, nas [2]webSignals
	for i, ipv6 := range []bool{false, true} {
		width := 20
		if ipv6 {
			width = 52
		}
		table := make([]byte, 4+2*width)
		binary.LittleEndian.PutUint32(table, 2)
		row := table[4+width:]
		binary.LittleEndian.PutUint32(row, 5)
		if ipv6 {
			copy(row[4:], []byte{0x26, 0x06, 0x47, 0x00})
			copy(row[28:], []byte{0x20, 0x01, 0x48, 0x60})
		} else {
			copy(row[4:], []byte{10, 0, 0, 8})
			copy(row[12:], []byte{1, 2, 3, 4})
		}
		binary.BigEndian.PutUint16(row[width/2-2:], 53210)
		binary.BigEndian.PutUint16(row[width-4:], 443)
		web[i] = windowsWebRows(table, ipv6)
		if !web[i].allowed() {
			t.Errorf("missed established connection, IPv6=%v", ipv6)
		}
		if windowsWebRows(table[:3], ipv6) != incompleteTable || windowsWebRows(table[:len(table)-1], ipv6) != incompleteTable {
			t.Error("accepted truncated IP Helper response")
		}
		row[0] = 3
		if windowsWebRows(table, ipv6).allowed() {
			t.Error("accepted unestablished connection")
		}
		row[0] = 5
		if ipv6 {
			row[28] = 0xfd
		} else {
			row[12] = 10
		}
		if windowsWebRows(table, ipv6).allowed() {
			t.Error("accepted private destination")
		}
		binary.BigEndian.PutUint16(row[width-4:], 445)
		nas[i] = windowsWebRows(table, ipv6)
		first := table[4 : 4+width]
		copy(first, row)
		if ipv6 {
			first[28] = 0x20
		} else {
			first[12] = 1
		}
		binary.BigEndian.PutUint16(first[width-4:], 443)
		for range 2 {
			if windowsWebRows(table, ipv6) != publicWeb|privateFiles {
				t.Error("missed service or web client in a mixed TCP table")
			}
			for j := range row {
				first[j], row[j] = row[j], first[j]
			}
		}
		binary.BigEndian.PutUint16(row[width-4:], 1883)
		if !windowsWebRows(table, ipv6).allowed() {
			t.Error("unrelated private connection vetoed web demand")
		}
	}
	if (web[0] | nas[1]).allowed() || (nas[0] | web[1]).allowed() {
		t.Error("lost veto across IPv4 and IPv6 TCP tables")
	}
	if (web[0] | windowsWebRows(nil, true)).allowed() {
		t.Error("ignored an unreadable IPv6 table")
	}
}
