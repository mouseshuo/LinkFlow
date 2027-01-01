//go:build darwin || windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const adapter = "LinkFlow-Portable"

type core struct{ path, raw string }
type desktop struct {
	app     *controller
	applied bool
	source  [32]byte
}

func newInput(a *controller, key string) (input, error) {
	if key == "manual" {
		return plainInput{}, nil
	}
	if key != "clash" {
		return nil, errors.New("不支持的接入方式")
	}
	return &desktop{app: a}, nil
}
func (a *desktop) name() string   { return "clash" }
func (a *desktop) marker() string { return filepath.Join(a.app.dir, "managed-overlay") }
func field(raw, name string) string {
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, name+":") {
			continue
		}
		value := strings.TrimSpace(line[len(name)+1:])
		if len(value) > 1 && value[0] == '\'' && value[len(value)-1] == '\'' {
			return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		}
		if len(value) > 1 && value[0] == '"' {
			s, err := strconv.Unquote(value)
			if err == nil {
				return s
			}
			return ""
		}
		return value
	}
	return ""
}
func readCore() (*core, error) {
	f := filepath.Join(coreHome(), "clash-verge.yaml")
	b, err := os.ReadFile(f)
	if err != nil || len(b) > 8<<20 {
		return nil, errors.New("profile unavailable")
	}
	raw := strings.ReplaceAll(string(b), "\r\n", "\n")
	c := &core{field(raw, controlKey), raw}
	if c.path == "" || strings.ContainsAny(c.path, "\r\n") {
		return nil, errors.New("local controller missing")
	}
	return c, nil
}

// Only the existing local controller is used. Never expose its pipe name, token, or configuration.
func (c *core) api(method, path string, payload []byte) (int, []byte, error) {
	conn, err := coreSocket(c.path)
	if err != nil {
		return 0, nil, errors.New("local controller unavailable")
	}
	defer conn.Close()
	limit := 3 * time.Second
	if method == "PUT" {
		limit = 9 * time.Second
	}
	timer := time.AfterFunc(limit, func() { conn.Close() })
	defer timer.Stop()
	req, err := http.NewRequest(method, "http://localhost"+path, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Close = true

	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Write(conn) != nil {
		return 0, nil, errors.New("controller write failed")
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return 0, nil, errors.New("controller read failed")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	return response.StatusCode, body, err
}
func (c *core) mode() string {
	code, data, err := c.api("GET", "/configs", nil)
	var value struct{ Mode string }
	if err != nil || code != 200 || json.Unmarshal(data, &value) != nil {
		return ""
	}
	return strings.ToLower(value.Mode)
}
func (c *core) owns() (bool, error) {
	code, _, err := c.api("GET", "/proxies/"+adapter, nil)
	if err != nil || code != 200 && code != 404 {
		return false, errors.New("cannot verify overlay")
	}
	return code == 200, nil
}
func (c *core) apply(raw string) error {
	body, err := json.Marshal(map[string]string{"payload": raw})
	if err != nil {
		return err
	}
	status, _, err := c.api("PUT", "/configs?force=false", body)
	if err != nil || status < 200 || status >= 300 {
		return errors.New("controller rejected change")
	}
	return nil
}
func supported(raw string) bool {
	if strings.Contains(raw, adapter) {
		return false
	}
	for _, section := range []string{"proxies", "rules"} {
		head := "\n" + section + ":\n"
		if strings.Count(raw, head) != 1 || !strings.Contains(raw, head+"- ") {
			return false
		}
	}
	return true
}
func overlay(raw string, port int) (string, error) {
	if !supported(raw) || port <= 0 || port > 65535 {
		return "", errors.New("当前 Clash 配置格式不受支持")
	}
	node := fmt.Sprintf("- {name: %s, type: socks5, server: 127.0.0.1, port: %d, udp: false}\n", adapter, port)
	candidate := strings.Replace(raw, "\nproxies:\n", "\nproxies:\n"+node, 1)
	var entries []string
	for _, p := range []string{"linkflow", "linkflow.exe", "linkflow-cli.exe", "LinkFlow", "LinkFlow.exe", "LinkFlowCore", "LinkFlowCore.exe", "tailscaled.exe", "tailscale.exe", "ssh", "ssh.exe", "sshd", "sshd.exe"} {
		entries = append(entries, "- PROCESS-NAME,"+p+",DIRECT")
	}
	for _, n := range []string{"127.0.0.0/8", "10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12", "100.64.0.0/10", "169.254.0.0/16", "224.0.0.0/4"} {
		entries = append(entries, "- IP-CIDR,"+n+",DIRECT,no-resolve")
	}
	for _, name := range []string{"localhost", "local", "lan", "home.arpa", "internal"} {
		entries = append(entries, "- DOMAIN-SUFFIX,"+name+",DIRECT")
	}
	// Leave unknown services, voice/games, UDP, and existing explicit proxy policies alone.
	// Only download programs and download domains are rules ahead of the user's profile.
	apps := []string{"steam.exe", "steamservice.exe", "steamcmd.exe", "wegame.exe", "wegameservice.exe", "tgp_daemon.exe", "TinyDL.exe", "TinyDL64.exe", "TenioDL.exe", "TenioDL64.exe", "WeGameLauncher.exe", "WeGameDownload.exe", "WeGameMiniLoader.exe", "TGPDownloader.exe", "QQDL.exe", "epicgameslauncher.exe", "Battle.net.exe", "EADesktop.exe", "EAapp.exe", "UbisoftConnect.exe", "IDMan.exe", "aria2c.exe", "BaiduNetdisk.exe", "BaiduNetdiskHost.exe", "Motrix.exe", "Thunder.exe", "ThunderService.exe", "ThunderPlatform.exe", "qbittorrent.exe", "BitComet.exe", "FDM.exe", "NeatDM.exe", "curl.exe", "wget.exe", "DownloadTool.exe", "curl", "wget", "aria2c", "steam_osx", "Steam", "Steam Helper", "EpicGamesLauncher", "Motrix", "Thunder", "BaiduNetdisk", "qbittorrent", "FDM", "storedownloadd", "appstoreagent"}
	const prefix = "- AND,((NETWORK,TCP),(DST-PORT,80/443/8080/8443),("
	for _, p := range apps {
		entries = append(entries, prefix+"PROCESS-NAME,"+p+")),"+adapter)
	}
	for _, name := range []string{"steamcontent.com", "steamusercontent.com", "steamchina.com", "steamserver.net", "steamstatic.com", "steamcdn-a.akamaihd.net", "dl.delivery.mp.microsoft.com", "download.windowsupdate.com", "epicgames-download1.akamaized.net", "download.epicgames.com", "dlied1.qq.com", "dlied2.qq.com", "dlied3.qq.com", "gamedownload.myapp.com", "wegame.gtimg.com"} {
		entries = append(entries, prefix+"DOMAIN-SUFFIX,"+name+")),"+adapter)
	}
	// Preserve the order of all pre-existing direct/proxy decisions. Only clone
	// eligible explicit download and public mainland DIRECT rules for web TCP.
	before, after, _ := strings.Cut(candidate, "\nrules:\n")
	out := []string{before, "rules:"}
	out = append(out, entries...)
	inRules := true
	for _, line := range strings.Split(after, "\n") {
		if line != "" && !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#") {
			inRules = false
		}
		if inRules {
			x := strings.TrimPrefix(line, "- ")
			switch x {
			case "MATCH,DIRECT":
				out = append(out, "- AND,((NETWORK,TCP),(DST-PORT,80/443/8080/8443)),"+adapter)
			case "GEOIP,CN,DIRECT", "GEOSITE,cn,DIRECT", "RULE-SET,DownloadApps,DIRECT", "RULE-SET,cn_domain,DIRECT", "RULE-SET,cn_ip,DIRECT", "RULE-SET,ChinaDomain,DIRECT", "RULE-SET,ChinaIp,DIRECT":
				out = append(out, prefix+strings.TrimSuffix(x, ",DIRECT")+")),"+adapter)
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), nil
}
func validateProfile(raw string, dir string) error {
	file, err := os.CreateTemp(dir, "validation-*.yaml")
	if err != nil {
		return errors.New("private test directory unavailable")
	}
	name := file.Name()
	defer os.Remove(name)
	_, err = file.WriteString(raw)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.New("cannot stage profile")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, coreBinary(), "-t", "-d", coreHome(), "-f", name)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	hideProcess(cmd)
	if cmd.Run() != nil {
		return errors.New("Mihomo profile check failed")
	}
	return nil
}
func (a *desktop) start() error {
	c, err := readCore()
	if err != nil || c.mode() != "rule" {
		return errors.New("请启动 Clash Verge 并使用规则模式")
	}
	if live, e := c.owns(); e != nil || live {
		return errors.New("Clash 控制接口不可用，或存在同名规则")
	}
	if _, stat, e := c.api("GET", "/proxies/LinkFlow-Current-3", nil); e == nil && len(stat) > 0 && bytes.Contains(stat, []byte("LinkFlow-Current-3")) {
		return errors.New("请先停用其他版本的临时规则")
	}
	_, text, err := net.SplitHostPort(a.app.proxy)
	if err != nil {
		return err
	}
	port, _ := strconv.Atoi(text)
	proposed, err := overlay(c.raw, port)
	if err != nil {
		return err
	}
	if err = validateProfile(proposed, a.app.dir); err != nil {
		return errors.New("请检查 Mihomo 位置和原订阅，候选规则未能通过校验")
	}
	latest, err := readCore()
	if err != nil || latest.raw != c.raw || latest.mode() != "rule" {
		return errors.New("原配置已变化，未覆盖")
	}
	if saveFile(a.marker(), []byte("LinkFlow Portable\n")) != nil {
		return errors.New("无法创建恢复标记")
	}
	a.applied = true
	a.source = sha256.Sum256([]byte(c.raw))
	if err = c.apply(proposed); err != nil {
		return errors.New("临时规则加载失败")
	}
	return a.renew()
}
func (a *desktop) renew() error {
	c, err := readCore()
	if err != nil || sha256.Sum256([]byte(c.raw)) != a.source || c.mode() != "rule" {
		return errors.New("Clash 状态变化，停止临时分流")
	}
	if live, err := c.owns(); err != nil || !live {
		return errors.New("Clash 已重新载入，请再次选择设备")
	}
	return nil
}
func (a *desktop) stop() error {
	if !a.applied {
		if _, err := os.Stat(a.marker()); os.IsNotExist(err) {
			return nil
		}
	}
	c, err := readCore()
	if err != nil {
		return err
	}
	live, err := c.owns()
	if err != nil {
		return err
	}
	if live {
		if strings.Contains(c.raw, adapter) {
			return errors.New("overlay conflict")
		}
		if err = c.apply(c.raw); err != nil {
			return err
		}
		live, err = c.owns()
		if err != nil || live {
			return errors.New("restore not confirmed")
		}
	}
	a.applied = false
	if err = os.Remove(a.marker()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
