package activity

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"testing"
)

// Fixtures only. Never query the host's live connections in tests.
func TestWebClient(t *testing.T) {
	src := netip.MustParseAddrPort("192.168.1.5:53210")
	public := netip.MustParseAddr("1.2.3.4")
	for _, port := range []uint16{80, 443, 8080, 8443} {
		if !clientSignals(src, netip.AddrPortFrom(public, port)).allowed() {
			t.Errorf("missed public port %d", port)
		}
	}
	for _, port := range []uint16{0, 22, 53, 445, 8081, 65535} {
		if clientSignals(src, netip.AddrPortFrom(public, port)).allowed() {
			t.Errorf("accepted non-web port %d", port)
		}
	}
	for i, ip := range []string{
		"0.1.2.3", "10.0.0.5", "100.64.0.1", "100.127.255.254", "127.0.0.1",
		"169.254.1.1", "172.31.1.1", "192.0.0.1", "192.0.2.1", "192.88.99.1",
		"192.168.1.9", "198.19.255.255", "198.51.100.42", "203.0.113.4", "224.1.1.1",
		"240.0.0.1", "255.255.255.255", "::ffff:10.0.0.1", "::ffff:100.99.0.1",
	} {
		if clientSignals(src, netip.AddrPortFrom(netip.MustParseAddr(ip), 8443)).allowed() {
			t.Errorf("accepted nonpublic IPv4 fixture %d", i)
		}
	}
	src6 := netip.MustParseAddrPort("[2606:4700::11]:53210")
	for i, ip := range []string{
		"::", "::1", "fe80::1", "fd00::1", "ff02::1", "64:ff9b::a00:1",
		"2001::1", "2001:2::1", "2001:db8::1", "2002::1", "3ffe::1", "3fff::1",
	} {
		if clientSignals(src6, netip.AddrPortFrom(netip.MustParseAddr(ip), 443)).allowed() {
			t.Errorf("accepted nonpublic IPv6 fixture %d", i)
		}
	}
	for _, endpoint := range []string{"127.0.0.1:54321", "1.2.3.4:54321", "10.0.0.1:80", "10.0.0.1:8080"} {
		if clientSignals(netip.MustParseAddrPort(endpoint), netip.AddrPortFrom(public, 443)).allowed() {
			t.Error("accepted loopback, self-connection or local service")
		}
	}
}

func TestWebPrivateFileServices(t *testing.T) {
	for _, port := range []uint16{22, 139, 445, 548, 873, 2049} {
		for _, pair := range [][2]string{
			{"10.0.0.5", "192.168.7.3"},
			{"fd00::1", "fc00::2"},
			{"169.254.20.10", "169.254.20.11"},
			{"fe80::1%en0", "fe80::2%en0"},
			{"::ffff:10.0.0.5", "::ffff:172.16.0.2"},
		} {
			local := netip.AddrPortFrom(netip.MustParseAddr(pair[0]), 53210)
			remote := netip.AddrPortFrom(netip.MustParseAddr(pair[1]), port)
			if clientSignals(local, remote) != privateFiles {
				t.Errorf("missed private file service on port %d", port)
			}
			if clientSignals(remote, local) != 0 {
				t.Errorf("local listener on port %d counted as a file client", port)
			}
		}
	}
	for _, pair := range [][2]string{
		{"127.0.0.1:54000", "127.0.0.1:445"},
		{"[::1]:54000", "[::1]:2049"},
		{"10.0.0.5:54000", "10.0.0.5:22"},
		{"10.0.0.5:54000", "10.0.0.3:1883"},
		{"10.0.0.5:54000", "10.0.0.3:8443"},
		{"10.0.0.5:54000", "100.64.0.3:445"},
		{"10.0.0.5:54000", "1.2.3.4:22"},
		{"10.0.0.5:2049", "10.0.0.3:445"},
	} {
		signal := clientSignals(netip.MustParseAddrPort(pair[0]), netip.MustParseAddrPort(pair[1]))
		if signal != 0 || !(publicWeb | signal).allowed() {
			t.Error("unrelated connection vetoed web demand")
		}
	}
}

func checkMixedWebTables(t *testing.T, parse func([]byte) webSignals, web4, web6, nas4, nas6, other []byte) {
	t.Helper()
	scan := func(rows ...[]byte) webSignals {
		return webRows(bytes.NewReader(bytes.Join(rows, nil)), parse)
	}
	for _, pair := range [][2][]byte{{web4, nas4}, {web6, nas6}, {web4, nas6}, {web6, nas4}} {
		web, nas := pair[0], pair[1]
		if !scan(web, other).allowed() || !scan(other, web).allowed() {
			t.Fatal("an unrelated LAN connection vetoed web demand")
		}
		if scan(web, nas) != publicWeb|privateFiles || scan(nas, web) != publicWeb|privateFiles {
			t.Fatal("one connection masked the other in the same table")
		}
		if (scan(web) | scan(nas)).allowed() || (scan(nas) | scan(web)).allowed() {
			t.Fatal("veto lost across separate tables")
		}
		if (scan(web) | webRows(webReadError{}, parse)).allowed() || (scan(web) | scan(nil)).allowed() {
			t.Fatal("accepted a partial view after another family failed")
		}
		if !(scan(web) | scan([]byte("header\n"))).allowed() {
			t.Fatal("a readable table without connections vetoed web demand")
		}
	}
}

func TestWebProcRows(t *testing.T) {
	// procfs emits native-endian words even for IPv6.
	endpoint := func(ip string, port int) string {
		addr := netip.MustParseAddr(ip).AsSlice()
		var s strings.Builder
		for len(addr) > 0 {
			fmt.Fprintf(&s, "%08X", binary.NativeEndian.Uint32(addr))
			addr = addr[4:]
		}
		return fmt.Sprintf("%s:%04X", s.String(), port)
	}
	row := func(src, dst string, port int, state string) []byte {
		return []byte("   8: " + endpoint(src, 53210) + " " + endpoint(dst, port) + " " + state + " 00000000:00000000\n")
	}
	checkMixedWebTables(t, procWebRow,
		row("10.0.0.1", "1.2.3.4", 443, "01"),
		row("2606:4700::11", "2001:4860::1", 443, "01"),
		row("10.0.0.1", "10.0.0.2", 445, "01"),
		row("fd00::1", "fd00::2", 2049, "01"),
		row("10.0.0.1", "10.0.0.2", 1883, "01"))
	if procWebRow(row("10.0.0.1", "10.0.0.2", 445, "06")) != 0 {
		t.Fatal("closed SMB connection counted as an active client")
	}
	for _, tc := range []struct {
		src, dst, state string
		port            int
		want            bool
	}{
		{"10.0.0.1", "1.2.3.4", "01", 443, true},
		{"2606:4700::11", "2001:4860::1", "01", 8080, true},
		{"::ffff:10.0.0.1", "::ffff:1.2.3.4", "01", 80, true},
		{"10.0.0.1", "10.0.0.2", "01", 8443, false},
		{"10.0.0.1", "1.2.3.4", "01", 445, false},
		{"10.0.0.1", "1.2.3.4", "02", 443, false},
		{"10.0.0.1", "1.2.3.4", "06", 443, false},
		{"10.0.0.1", "1.2.3.4", "0A", 443, false},
	} {
		if got := procWebRow(row(tc.src, tc.dst, tc.port, tc.state)).allowed(); got != tc.want {
			t.Errorf("state %s port %d: got %v, want %v", tc.state, tc.port, got, tc.want)
		}
	}
	for _, data := range []string{"", "067:AABB", "Z400000A:01BB", "04030201:01XX", "04030201-01BB"} {
		if procEndpoint([]byte(data)).IsValid() {
			t.Error("accepted malformed procfs endpoint")
		}
	}
}

func TestWebNetstatRows(t *testing.T) {
	const scoped = "tcp6 0 0 fe80::1%en0.51234 fe80::2%en0.445 ESTABLISHED\n"
	const web = "tcp4 0 0 10.0.0.1.51002 1.2.3.4.443 ESTABLISHED\n"
	if signals := webRows(strings.NewReader(web+scoped), netstatWebRow); signals != publicWeb|privateFiles || signals.allowed() {
		t.Fatal("web keepalive masked a scoped file transfer")
	}
	checkMixedWebTables(t, netstatWebRow,
		[]byte("tcp4 0 0 10.0.0.1.51002 1.2.3.4.443 ESTABLISHED\n"),
		[]byte("tcp6 0 0 2606:4700::11.51002 2001:4860::1.443 ESTABLISHED\n"),
		[]byte("tcp4 0 0 10.0.0.1.51003 10.0.0.2.548 ESTABLISHED\n"),
		[]byte("tcp6 0 0 fd00::1.700 fd00::2.2049 ESTABLISHED\n"),
		[]byte("tcp4 0 0 10.0.0.1.51004 10.0.0.2.1883 ESTABLISHED\n"))
	for i, tc := range []struct {
		row string
		ok  bool
	}{
		{"tcp4   0 0  192.168.2.1.51002  1.2.3.4.443  ESTABLISHED", true},
		{"tcp6   0 0  2606:4700::11.51234  2001:4860::1.8443  ESTABLISHED", true},
		{"tcp4   0 0  10.0.0.4.50000  192.168.2.5.443  ESTABLISHED", false},
		{"tcp4   0 0  10.0.0.4.50000  1.2.3.4.443  CLOSE_WAIT", false},
		{"tcp4   0 0  10.0.0.4.50000  1.2.3.4.https  ESTABLISHED", false},
		{"tcp6   0 0  2606:4700::11.51234  2001:4860:...443  ESTABLISHED", false},
		{"tcp4   ? ?  10.0.0.4.50000  1.2.3.4.443  ESTABLISHED", false},
		{"udp4   0 0  10.0.0.4.50000  1.2.3.4.443  ESTABLISHED", false},
		{"tcp4   0 0  *.80  *.*  LISTEN", false},
	} {
		if got := netstatWebRow([]byte(tc.row)).allowed(); got != tc.ok {
			t.Errorf("netstat fixture %d: got %v", i, got)
		}
	}
}

type webReadError struct{}

func (webReadError) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestWebRowsRequireCompleteInput(t *testing.T) {
	const line = "tcp4 0 0 10.0.0.4.50000 1.2.3.4.443 ESTABLISHED\n"
	const scoped = "tcp6 0 0 fe80::1%test.51234 fe80::2%test.1883 ESTABLISHED\n"
	if !webRows(strings.NewReader("header\n"+line+"other\n"+scoped), netstatWebRow).allowed() {
		t.Fatal("missed complete table")
	}
	for i, r := range []io.Reader{
		strings.NewReader("header\n"),
		strings.NewReader(strings.TrimSuffix(line, "\n")),
		strings.NewReader(line + "tcp6 0 0 fd00::1.51234 fd00:...445 ESTABLISHED\n"),
		io.MultiReader(strings.NewReader(line), webReadError{}),
		strings.NewReader(line + strings.Repeat("x", 4096) + "\n"),
		strings.NewReader(line + strings.Repeat("x\n", maxWebTable/2)),
	} {
		if webRows(r, netstatWebRow).allowed() {
			t.Errorf("incomplete or oversized table fixture %d was accepted", i)
		}
	}
}

func BenchmarkWebRows(b *testing.B) {
	for _, tc := range []struct {
		name, line string
		match      func([]byte) webSignals
	}{
		{"proc", "  12: 0500000A:C001 0400000A:01BB 01 00000000:00000000\n", procWebRow},
		{"netstat", "tcp4  0 0  10.0.0.5.49153  10.0.0.4.443  ESTABLISHED\n", netstatWebRow},
	} {
		b.Run(tc.name, func(b *testing.B) {
			raw := strings.Repeat(tc.line, 1000)
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			for b.Loop() {
				webRows(strings.NewReader(raw), tc.match)
			}
		})
	}
}
