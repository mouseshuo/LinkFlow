package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type gateway struct {
	a       *controller
	netname string
	subnet  netip.Prefix
	ln      net.Listener
	owner   string
}

func newInput(a *controller, key string) (input, error) {
	if key == "manual" {
		return plainInput{}, nil
	}
	if key != "router" || !inputSupported(key) || os.Geteuid() != 0 || !regexp.MustCompile("^[a-zA-Z0-9_.-]{1,15}$").MatchString(gatewayInterface) {
		return nil, errors.New("需要 root 和指定的 LAN 网桥接口")
	}
	return &gateway{a: a, netname: gatewayInterface, owner: filepath.Join(a.dir, "gateway-owned")}, nil
}
func (g *gateway) name() string { return "router" }
func nftCmd(data string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", args...)
	cmd.Stdin = strings.NewReader(data)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
func (g *gateway) rules(ip string, excluded []string) string {
	reserved := "0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.0.0.0/24, 192.0.2.0/24, 192.88.99.0/24, 192.168.0.0/16, 198.18.0.0/15, 198.51.100.0/24, 203.0.113.0/24, 224.0.0.0/3"
	skip := g.updateExclusions(excluded)
	return "add table ip linkflow_portable\n" +
		"add set ip linkflow_portable enabled { type ifname; flags timeout; timeout 12s; }\n" +
		"add set ip linkflow_portable senders { type ipv4_addr; }\n" + skip +
		"add chain ip linkflow_portable clients { type nat hook prerouting priority -102; policy accept; }\n" +
		"add rule ip linkflow_portable clients ip saddr != " + g.subnet.Masked().String() + " return\n" +
		"add rule ip linkflow_portable clients ip saddr " + ip + " return\n" +
		"add rule ip linkflow_portable clients ip saddr @senders return\n" +
		"add rule ip linkflow_portable clients ip daddr { " + reserved + " } return\n" +
		"add rule ip linkflow_portable clients iifname @enabled tcp dport { 80, 443, 8080, 8443 } counter redirect to :17938\n"
}
func (g *gateway) updateExclusions(addrs []string) string {
	s := "flush set ip linkflow_portable senders\n"
	seen := map[netip.Addr]bool{}
	for _, v := range addrs {
		ip, err := netip.ParseAddr(v)
		if err == nil && ip.Is4() && g.subnet.Contains(ip) && !seen[ip] {
			seen[ip] = true
			s += "add element ip linkflow_portable senders { " + ip.String() + " }\n"
		}
	}
	return s
}
func (g *gateway) exclusions() ([]string, string, error) {
	g.a.mu.Lock()
	defer g.a.mu.Unlock()
	if g.a.cfg.Parent == nil {
		return nil, "", errors.New("网关接入端需先加入一台独立的主机")
	}
	parent, _, _ := net.SplitHostPort(g.a.cfg.Parent.Address)
	return append([]string{parent}, g.a.gatewaySkip...), lanKey(g.a.gatewaySkip), nil
}
func (g *gateway) acknowledge(key string) {
	g.a.mu.Lock()
	defer g.a.mu.Unlock()
	if g.a.gatewayAck != key {
		g.a.gatewayAck = key
		g.a.notify()
	}
}
func (g *gateway) refresh() string {
	return "flush set ip linkflow_portable enabled\nadd element ip linkflow_portable enabled { \"" + g.netname + "\" timeout 12s }\n"
}
func (g *gateway) start() error {
	iface, err := net.InterfaceByName(g.netname)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return errors.New("指定的 LAN 网桥未连接")
	}
	if _, err = os.Stat("/sys/class/net/" + g.netname + "/bridge"); err != nil {
		return errors.New("仅支持明确指定的 Linux LAN 网桥")
	}
	ips, err := iface.Addrs()
	if err != nil {
		return err
	}
	g.subnet = netip.Prefix{}
	for _, i := range ips {
		p, e := netip.ParsePrefix(i.String())
		if e == nil && p.Addr().Is4() && p.Addr().IsPrivate() && p.Bits() >= 8 && p.Bits() <= 30 {
			g.subnet = p
			break
		}
	}
	if !g.subnet.IsValid() {
		return errors.New("网桥缺少可用的私有 IPv4 地址")
	}
	records, err := nftCmd("", "list", "tables")
	if err != nil || strings.Contains(records, "table ip linkflow_portable") || strings.Contains(records, "table ip linkflow_v3") {
		return errors.New("nftables 不可用，或已有其他汇流规则")
	}
	skip, ack, err := g.exclusions()
	if err != nil {
		return err
	}
	ip := g.subnet.Addr().String()
	rules := g.rules(ip, skip) + g.refresh()
	if _, err := nftCmd(rules, "-c", "-f", "-"); err != nil {
		return errors.New("网关规则预检失败")
	}
	l, err := net.Listen("tcp4", net.JoinHostPort(ip, "17938"))
	if err != nil {
		return err
	}
	g.ln = l
	if err = saveFile(g.owner, []byte("linkflow_portable\n")); err != nil {
		l.Close()
		return err
	}
	if _, err = nftCmd(rules, "-f", "-"); err != nil {
		l.Close()
		return errors.New("网关未能应用规则")
	}
	go g.accept(l, g.subnet)
	g.acknowledge(ack)
	return nil
}
func (g *gateway) renew() error {
	skip, ack, err := g.exclusions()
	if err != nil {
		return err
	}
	if _, err := nftCmd(g.updateExclusions(skip)+g.refresh(), "-f", "-"); err != nil {
		return errors.New("网关规则续期失败")
	}
	g.acknowledge(ack)
	return nil
}
func (g *gateway) stop() error {
	if g.ln != nil {
		g.ln.Close()
		g.ln = nil
	}
	if _, err := os.Stat(g.owner); os.IsNotExist(err) {
		return nil
	}
	records, err := nftCmd("", "list", "tables")
	if err != nil {
		return err
	}
	if strings.Contains("\n"+records, "\ntable ip linkflow_portable\n") {
		if _, err = nftCmd("", "delete", "table", "ip", "linkflow_portable"); err != nil {
			return err
		}
	}
	if err = os.Remove(g.owner); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
func (g *gateway) accept(l net.Listener, lan netip.Prefix) {
	limit := make(chan struct{}, 32)
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		if !lan.Contains(conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()) {
			conn.Close()
			continue
		}
		select {
		case limit <- struct{}{}:
			go func(c net.Conn) {
				defer func() { <-limit; c.Close() }()
				ip, port, err := original(c.(*net.TCPConn))
				if err != nil {
					return
				}
				dest := net.JoinHostPort(ip.String(), strconv.Itoa(port))
				if !validWeb(dest) {
					return
				}
				target, err := g.a.open(g.a.ctx, dest)
				if err != nil {
					return
				}
				defer target.Close()
				bridgeTCP(c, target)
			}(conn)
		default:
			conn.Close()
		}
	}
}
func original(c *net.TCPConn) (net.IP, int, error) {
	socket, err := c.SyscallConn()
	if err != nil {
		return nil, 0, err
	}
	var addr [16]byte
	size := uint32(len(addr))
	var status syscall.Errno
	err = socket.Control(func(fd uintptr) {
		_, _, status = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.IPPROTO_IP, 80, uintptr(unsafe.Pointer(&addr[0])), uintptr(unsafe.Pointer(&size)), 0)
	})
	if err != nil || status != 0 || size != 16 || binary.NativeEndian.Uint16(addr[:2]) != syscall.AF_INET {
		return nil, 0, errors.New("original address unavailable")
	}
	return net.IP(addr[4:8]), int(binary.BigEndian.Uint16(addr[2:4])), nil
}
