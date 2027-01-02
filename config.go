package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const version = "3.4.0"
const peerPort = 19467
const defaultProxy = 17839
const deviceLimit = 32
const maxStreams = 96
const serverName = "linkflow.local"

type identity struct{ ID, Name, Platform string }
type member struct {
	Mobile   bool         `json:",omitempty"`
	LAN      *lanEndpoint `json:",omitempty"`
	Identity identity
	Digest   string
	Manage   bool
}
type registration struct {
	ID, Host, Address, Token string
	Certificate              []byte
	Manage                   bool
}
type config struct {
	MobilePaused     bool `json:",omitempty"`
	ClassicBinding   string
	Local            identity
	Listen           string
	ListenScope      listenScope `json:",omitzero"`
	Certificate, Key []byte
	Members          map[string]member
	Parent           *registration
	Share, Adaptive  bool
	Extra            []string
	Domains          []string
	ProxyPort        int
	Backend          string
	RouterURL        string
}

func randText(n int) string {
	v := make([]byte, n)
	if _, err := rand.Read(v); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(v)
}
func digest(text string) string { d := sha256.Sum256([]byte(text)); return hex.EncodeToString(d[:]) }
func platformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		if _, err := os.Stat("/etc/openwrt_release"); err == nil {
			return "OpenWrt"
		}
		return "Linux"
	case "android":
		return "Android"
	}
	return runtime.GOOS
}
func cleanName(name string) bool {
	if name != strings.TrimSpace(name) || len(name) == 0 || utf8.RuneCountInString(name) > 30 || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" .-_()（）·", r)) {
			return false
		}
	}
	return true
}
func goodID(s string) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(b) == 16 && base64.RawURLEncoding.EncodeToString(b) == s
}
func goodPlatform(s string) bool {
	switch s {
	case "macOS", "Windows", "Linux", "Android", "OpenWrt", "FreeBSD", "freebsd":
		return true
	}
	return false
}
func (d identity) valid() bool { return goodID(d.ID) && cleanName(d.Name) && goodPlatform(d.Platform) }
func createIdentity(name string) (config, error) {
	kind := platformName()
	if name == "" {
		name = kind + " " + strings.ToUpper(randText(4)[:4])
	}
	if !cleanName(name) {
		return config{}, errors.New("请使用 1 到 30 个文字、数字或空格作为设备名称")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return config{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return config{}, err
	}
	now := time.Now()
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: serverName}, DNSNames: []string{serverName},
		NotBefore: now.Add(-48 * time.Hour), NotAfter: now.AddDate(5, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	cert, err := x509.CreateCertificate(rand.Reader, tpl, tpl, pub, priv)
	if err != nil {
		return config{}, err
	}
	return config{Local: identity{randText(16), name, kind}, Certificate: cert, Key: priv, Members: map[string]member{}, Adaptive: true, ProxyPort: defaultProxy, Backend: "manual", Extra: []string{}, Domains: []string{"steamcontent.com", "steamserver.net", "epicgames.com"}}, nil
}
func (c config) serverTLS() (*tls.Config, error) {
	if len(c.Key) != ed25519.PrivateKeySize {
		return nil, errors.New("本机设备密钥无效")
	}
	cert, err := x509.ParseCertificate(c.Certificate)
	if err != nil {
		return nil, err
	}
	priv := ed25519.PrivateKey(c.Key)
	if !priv.Public().(ed25519.PublicKey).Equal(cert.PublicKey) || time.Now().After(cert.NotAfter) {
		return nil, errors.New("本机证书不匹配或已过期")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{c.Certificate}, PrivateKey: priv, Leaf: cert}}, NextProtos: []string{"linkflow/1"}}, nil
}
func clientTLS(der []byte) (*tls.Config, error) {
	cert, err := x509.ParseCertificate(der)
	if err != nil || cert.IsCA || cert.VerifyHostname(serverName) != nil || time.Now().After(cert.NotAfter) {
		return nil, errors.New("配对证书无效或已过期")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: serverName, NextProtos: []string{"linkflow/1"}}, nil
}
func (c config) copy() config {
	v := c
	v.Members = map[string]member{}
	for k, m := range c.Members {
		v.Members[k] = m
	}
	v.Extra = append([]string{}, c.Extra...)
	v.Domains = append([]string{}, c.Domains...)
	return v
}
func saveFile(p string, data []byte) error {
	d := filepath.Dir(p)
	f, err := os.CreateTemp(d, ".linkflow-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}
func saveConfig(dir string, c config) error {
	if c.Listen == "" {
		c.ListenScope = listenScope{}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return saveFile(filepath.Join(dir, "config.json"), b)
}
func readConfig(dir, name string, port int) (config, error) {
	file := filepath.Join(dir, "config.json")
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		c, err := createIdentity(name)
		if err != nil {
			return config{}, err
		}
		if port >= 0 {
			c.ProxyPort = port
		}
		if !validProxyPort(c.ProxyPort) {
			return config{}, errors.New("本地代理端口需要在 1024 到 65535 之间")
		}
		return c, saveConfig(dir, c)
	}
	if err != nil {
		return config{}, err
	}
	var c config
	if len(b) > 1024*1024 || json.Unmarshal(b, &c) != nil || !c.Local.valid() || !validProxyPort(c.ProxyPort) || len(c.Members) > deviceLimit {
		return config{}, errors.New("本地配置不可用，请保留原文件并检查版本")
	}
	if c.Members == nil {
		c.Members = map[string]member{}
	}
	if c.Listen != "" && !validEndpoint(c.Listen) {
		return config{}, errors.New("主机地址无效")
	}
	if c.Parent != nil && ((!validEndpoint(c.Parent.Address) && !mobileEndpoint(c.Parent.Address)) || !goodID(c.Parent.ID) || len(c.Parent.Token) != 43 || len(c.Members) > 0) {
		return config{}, errors.New("当前配对无效")
	}
	if _, err := c.serverTLS(); err != nil {
		return config{}, err
	}
	// Credentials are per device. Rewrite older configurations only after
	// validation, dropping the obsolete group verifier but keeping pairings.
	var old struct {
		Account json.RawMessage
		Parent  *struct{ Account string }
	}
	if json.Unmarshal(b, &old) == nil && (len(old.Account) > 0 || old.Parent != nil && old.Parent.Account != "") {
		if err := saveConfig(dir, c); err != nil {
			return config{}, err
		}
	}
	return c, nil
}
func validProxyPort(port int) bool { return port == 0 || port >= 1024 && port <= 65535 }
func dirForApp() string {
	if v := os.Getenv("LINKFLOW_HOME"); v != "" {
		return v
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "LinkFlow-Portable")
}
func ensureDir(dir string) error {
	if dir == "" {
		return errors.New("请指定应用数据目录")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("需要独立的本地数据目录")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("数据目录只能由当前用户访问，请创建权限为 700 的独立目录")
	}
	return nil
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func privateIP(ip netip.Addr) bool {
	return ip.Is4() && (ip.IsPrivate() || ip.IsLoopback() || cgnat.Contains(ip))
}
func validEndpoint(addr string) bool {
	endpoint, err := netip.ParseAddrPort(addr)
	return err == nil && endpoint.Port() >= 1024 && privateIP(endpoint.Addr()) && endpoint.String() == addr
}

type networkCard struct {
	Name, Address string
	Private       bool
}

var mobileCards atomic.Pointer[[]networkCard]

func networkCards() []networkCard {
	addrs := localIPv4()
	out := make([]networkCard, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, addr.networkCard)
	}
	return out
}

func localIPv4() []localAddress {
	var out []localAddress
	if cards := mobileCards.Load(); cards != nil {
		for _, card := range *cards {
			out = append(out, localAddress{card, listenScope{Interface: card.Name}})
		}
		return out
	}
	nics, _ := net.Interfaces()
	for _, n := range nics {
		if n.Flags&net.FlagUp == 0 || n.Flags&net.FlagLoopback != 0 {
			continue
		}
		scope := interfaceScope(n)
		ips, _ := n.Addrs()
		for _, addr := range ips {
			p, err := netip.ParsePrefix(addr.String())
			if err != nil || !p.Addr().Is4() || !p.Addr().IsGlobalUnicast() {
				continue
			}
			scope.Subnet = p.Masked()
			out = append(out, localAddress{networkCard{n.Name, p.Addr().String(), privateIP(p.Addr())}, scope})
		}
	}
	return out
}
func ownIP(s string) bool {
	if s == "127.0.0.1" {
		return true
	}
	for _, c := range networkCards() {
		if c.Address == s {
			return true
		}
	}
	return false
}
func checkedListen(s string) error {
	if !validEndpoint(s) {
		return errors.New("请选择局域网或组网工具的本机 IPv4 地址")
	}
	ep, _ := netip.ParseAddrPort(s)
	if !ownIP(ep.Addr().String()) {
		return fmt.Errorf("本机未连接所选网卡")
	}
	return nil
}
