package activity

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/netip"
	"strconv"
)

// Consume only bounded, complete snapshots. Discard each line immediately
// and keep only the result, even when waiting for a command to finish.
func webRows(r io.Reader, match func([]byte) webSignals) webSignals {
	input := &io.LimitedReader{R: r, N: maxWebTable + 1}
	reader := bufio.NewReaderSize(input, 2048)
	var signals webSignals
	for {
		row, err := reader.ReadSlice('\n')
		if err != nil {
			clear(row)
			if err != io.EOF || len(row) != 0 || input.N == 0 || input.N == maxWebTable+1 {
				return incompleteTable
			}
			return signals
		}
		signals |= match(row)
		clear(row)
	}
}

func firstFields(row []byte, fields [][]byte) bool {
	for word := range bytes.FieldsSeq(row) {
		fields[0] = word
		fields = fields[1:]
		if len(fields) == 0 {
			return true
		}
	}
	return false
}

func decimalField(word []byte) bool {
	for _, c := range word {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(word) > 0
}

func procWebRow(row []byte) webSignals {
	// Only the slot, endpoints and TCP state. Stop before all other fields.
	var f [4][]byte
	if !firstFields(row, f[:]) || string(f[3]) != "01" {
		return 0
	}
	if len(f[1]) != len(f[2]) || !bytes.HasSuffix(f[0], []byte(":")) || !decimalField(f[0][:len(f[0])-1]) {
		return incompleteTable
	}
	remote := procEndpoint(f[2])
	if !remote.IsValid() {
		return incompleteTable
	}
	if !webPort(remote.Port()) && !filePort(remote.Port()) {
		return 0
	}
	return clientSignals(procEndpoint(f[1]), remote)
}

func procEndpoint(field []byte) netip.AddrPort {
	n := len(field) - 5
	if (n != 8 && n != 32) || field[n] != ':' {
		return netip.AddrPort{}
	}
	var addr [16]byte
	var port [2]byte
	if _, err := hex.Decode(addr[:], field[:n]); err != nil {
		return netip.AddrPort{}
	}
	if _, err := hex.Decode(port[:], field[n+1:]); err != nil {
		return netip.AddrPort{}
	}
	// procfs prints each address as one or four native-endian 32-bit words.
	for i := 0; i < n/2; i += 4 {
		binary.NativeEndian.PutUint32(addr[i:], binary.BigEndian.Uint32(addr[i:]))
	}
	ip, _ := netip.AddrFromSlice(addr[:n/2])
	return netip.AddrPortFrom(ip, binary.BigEndian.Uint16(port[:]))
}

func netstatWebRow(row []byte) webSignals {
	var f [6][]byte
	if !firstFields(row, f[:]) || string(f[5]) != "ESTABLISHED" || !bytes.HasPrefix(f[0], []byte("tcp")) {
		return 0
	}
	if (string(f[0]) != "tcp4" && string(f[0]) != "tcp6") || !decimalField(f[1]) || !decimalField(f[2]) {
		return incompleteTable
	}
	remote := netstatEndpoint(f[4])
	if !remote.IsValid() || remote.Addr().Is4() != (string(f[0]) == "tcp4") {
		return incompleteTable
	}
	if !webPort(remote.Port()) && !filePort(remote.Port()) {
		return 0
	}
	return clientSignals(netstatEndpoint(f[3]), remote)
}

func netstatEndpoint(field []byte) netip.AddrPort {
	// BSD netstat separates numeric ports with a final dot for both families.
	i := bytes.LastIndexByte(field, '.')
	if i < 1 || len(field)-i > 6 {
		return netip.AddrPort{}
	}
	port, err := strconv.ParseUint(string(field[i+1:]), 10, 16)
	if err != nil {
		return netip.AddrPort{}
	}
	// Discard link-local interface zones without interning interface names.
	addr, _, scoped := bytes.Cut(field[:i], []byte("%"))
	ip, err := netip.ParseAddr(string(addr))
	if err != nil || scoped && !ip.IsLinkLocalUnicast() {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ip, uint16(port))
}
