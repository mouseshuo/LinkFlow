package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var startTray func(*localUI) func()

type flags struct {
	solo                                                      bool
	dir, name, classicFile, classicServer, classicHost, bemfa string
	headless, printURL, native, version, gui, tray            bool
	port                                                      int
}

func parseFlags() flags {
	var f flags
	flag.BoolVar(&f.solo, "download-only", runtime.GOOS == "windows" && strings.EqualFold(filepath.Base(os.Args[0]), "LinkFlowDownload.exe"), "只打开多连接下载窗口，使用当前系统线路")
	flag.StringVar(&f.dir, "data-dir", dirForApp(), "私有配置目录，可使用 LINKFLOW_HOME")
	flag.StringVar(&f.name, "name", "", "首次启动的设备名")
	flag.StringVar(&f.classicFile, "classic-file", "", "旧版控制端的本地配对文件")
	flag.StringVar(&f.classicServer, "classic-server", "", "旧版主机私网 IPv4:端口")
	flag.StringVar(&f.classicHost, "classic-id", "", "旧版主机 ID，默认取第一条线路")
	flag.StringVar(&f.bemfa, "bemfa-file", "", "可选开关的私有配置，默认不连接")
	flag.StringVar(&gatewayInterface, "gateway", "", "允许选择网关接入的 Linux LAN 网桥名")
	flag.BoolVar(&f.headless, "headless", false, "只启动服务")
	flag.BoolVar(&f.printURL, "print-url", false, "打印一次性控制台链接")
	flag.BoolVar(&f.native, "native", false, "由 macOS 应用管理此进程")
	flag.BoolVar(&f.tray, "tray", false, "在 Windows 托盘中启动")
	flag.BoolVar(&f.gui, "gui", false, "使用图形提示")
	flag.BoolVar(&f.version, "version", false, "查看版本")
	flag.IntVar(&f.port, "proxy", -1, "本机代理端口，0 自动分配")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "汇流 LinkFlow %s\nlinkflow [参数] [命令]\n", version)
		flag.PrintDefaults()
		fmt.Fprintln(flag.CommandLine.Output(), `
运行中的实例支持以下命令
  status | system-status | open | url | check | stop
  trace-start | trace | trace-stop  本机短时连接诊断，15 分钟后清除
  invite IPv4:port [manage]      生成 10 分钟单次邀请
  join [share]                   从标准输入读取邀请（请勿放进命令行）
  target ID | mode pool|local|rules|off
  assist manual|auto             指定设备或空闲互助
  policy adaptive|round | share on|off
  backend manual|clash|router | name NAME
  forget ID | leave | stop-sharing | events
  interfaces [IP ...] | domains [NAME ...] | router [URL]`)
	}
	flag.Parse()
	return f
}
func cliCommand(args []string, input io.Reader) (command, error) {
	bad := errors.New("命令或参数无效，请执行 linkflow -help")
	if len(args) == 0 {
		return command{}, bad
	}
	cmd := command{Op: args[0]}
	n := len(args) - 1
	arg := ""
	if n > 0 {
		arg = args[1]
	}
	switch cmd.Op {
	case "invite":
		if n != 1 && !(n == 2 && args[2] == "manage") {
			return cmd, bad
		}
		cmd.Address = arg
		cmd.Manage = n == 2
	case "join":
		if n != 0 && !(n == 1 && arg == "share") {
			return cmd, bad
		}
		line, err := bufio.NewReader(io.LimitReader(input, 4097)).ReadString('\n')
		if err != nil && err != io.EOF || len(line) > 4096 {
			return cmd, bad
		}
		cmd.Invite = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		cmd.Share = n == 1
	case "leave", "stop-sharing", "check":
		if n != 0 {
			return cmd, bad
		}
	case "domains":
		cmd.Domains = args[1:]
	case "interfaces":
		cmd.Extra = args[1:]
	case "router":
		if n > 1 {
			return cmd, bad
		}
		cmd.RouterURL = arg
	default:
		if n != 1 {
			return cmd, bad
		}
		switch cmd.Op {
		case "target":
			cmd.Op = "select"
			cmd.ID = arg
		case "forget":
			cmd.ID = arg
		case "mode":
			cmd.Mode = arg
		case "assist":
			if arg != "manual" && arg != "auto" {
				return cmd, bad
			}
			cmd.Mode = arg
		case "name":
			cmd.Name = arg
		case "backend":
			cmd.Backend = arg
		case "policy":
			if arg != "adaptive" && arg != "round" {
				return cmd, bad
			}
			cmd.Adaptive = arg == "adaptive"
		case "share":
			if arg != "on" && arg != "off" {
				return cmd, bad
			}
			cmd.Share = arg == "on"
		default:
			return cmd, bad
		}
	}
	return cmd, nil
}
func clientCLI(r localAccess, args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "trace-start", "trace", "trace-stop":
			var body any
			if args[0] != "trace" {
				body = struct{}{}
			}
			b, err := r.call(args[0], body)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(b)
			return err
		case "open", "url":
			link, err := r.launchURL()
			if err != nil {
				return err
			}
			if args[0] == "url" {
				fmt.Println(link)
				return nil
			}
			return showApp(link)
		case "events", "status", "system-status":
			url := "state"
			if args[0] == "system-status" {
				url = "system/state"
			}
			if args[0] == "events" {
				url = "events.csv"
			}
			b, err := r.call(url, nil)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(b)
			return err
		case "stop":
			_, err := r.call("quit", struct{}{})
			return err
		}
	}
	cmd, err := cliCommand(args, os.Stdin)
	if err != nil {
		return err
	}
	b, err := r.call("action", cmd)
	if err != nil {
		return err
	}
	var result struct{ Value string }
	if json.Unmarshal(b, &result) != nil {
		return errors.New("控制端响应无效")
	}
	if result.Value != "" {
		fmt.Println(result.Value)
	} else {
		fmt.Println("OK")
	}
	return nil
}
func runApp(f flags, args []string) error {
	if f.version {
		fmt.Printf("LinkFlow %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if f.dir == "" {
		return errors.New("未找到用户配置目录，请指定 -data-dir")
	}
	dir, err := filepath.Abs(f.dir)
	if err != nil {
		return err
	}
	if f.solo {
		if f.classicFile != "" || f.classicServer != "" || f.bemfa != "" || gatewayInterface != "" {
			return errors.New("独立下载窗口不能同时启动设备服务")
		}
		dir = filepath.Join(dir, "DownloadsWindow")
	}
	if len(args) == 2 && (args[0] == "browser-install" || args[0] == "browser-remove") {
		if err := configureBrowser(args[1], args[0] == "browser-remove"); err != nil {
			return err
		}
		fmt.Println("OK")
		return nil
	}
	if len(args) > 0 {
		access, err := readRuntime(dir)
		if err != nil {
			return err
		}
		return clientCLI(access, args)
	}
	if err = ensureDir(dir); err != nil {
		return err
	}
	unlock, err := lockInstance(dir)
	if err != nil {
		if f.tray {
			return nil
		}
		if f.headless || f.bemfa != "" || f.classicFile != "" {
			return errors.New("配置目录正在使用中，请选择单独的 -data-dir")
		}
		r, err := readRuntime(dir)
		for retry := 0; err != nil && retry < 30; retry++ {
			time.Sleep(80 * time.Millisecond)
			r, err = readRuntime(dir)
		}
		if err != nil {
			return errors.New("无法锁定本机目录，请检查权限")
		}
		link, err := r.launchURL()
		if err != nil {
			return err
		}
		if f.native {
			fmt.Println("REUSE " + link)
			return nil
		}
		if f.printURL {
			fmt.Println(link)
			return nil
		}
		return showApp(link)
	}
	defer unlock()
	resetOwnedFile(dir)
	if f.port < -1 {
		return errors.New("无效的代理端口")
	}
	cfg, err := readConfig(dir, f.name, f.port)
	if err != nil {
		return err
	}
	c := newController(dir, cfg)
	c.solo = f.solo
	defer c.close()
	opt, err := readSwitch(f.bemfa)
	if err != nil {
		return err
	}
	if f.classicServer != "" || f.classicFile != "" || f.classicHost != "" {
		c.legacy, err = newClassic(f.classicFile, f.classicServer, f.classicHost)
		if err != nil {
			return err
		}
		if err := c.bindClassic(); err != nil {
			return err
		}
	} else if cfg.ClassicBinding != "" {
		return errors.New("此目录属于旧版控制端，请提供原配对参数或更换应用目录")
	} else if !f.solo {
		port := cfg.ProxyPort
		if f.port >= 0 {
			port = f.port
		}
		proxy, err := c.startProxy(port)
		if err != nil {
			return err
		}
		defer proxy.Close()
	}
	if !f.solo && c.legacy == nil {
		c.desktop, err = openDesktop(c)
		if err != nil {
			return err
		}
		if c.desktop != nil {
			defer c.desktop.close()
		}
	}
	if err = c.run(); err != nil {
		return err
	}
	if err = c.startSwitch(opt); err != nil {
		return err
	}
	ui, err := newUI(c)
	if err != nil {
		return err
	}
	defer ui.close()
	if !f.headless && !f.native && !f.printURL && !f.solo && startTray != nil {
		defer startTray(ui)()
	}
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupts)
	if f.native || f.printURL || !f.headless {
		link := "http://" + ui.access.Addr + "/#" + ui.issue()
		switch {
		case f.native:
			fmt.Println("OWN " + link)
			go func() { _, _ = io.Copy(io.Discard, os.Stdin); ui.requestStop() }()
		case f.printURL:
			fmt.Println(link)
		case !f.headless && !(f.tray && startTray != nil):
			if err = showApp(link); err != nil {
				return errors.New("未能打开控制台，可用 -headless 启动服务后执行 url")
			}
		}
	}
	select {
	case <-interrupts:
	case <-ui.quit:
	}
	return nil
}
func main() {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "chrome-extension://") {
		serveBrowser(os.Args[1], os.Stdin, os.Stdout)
		return
	}
	f := parseFlags()
	if err := runApp(f, flag.Args()); err != nil {
		if f.gui || (runtime.GOOS == "windows" && !f.headless && flag.NArg() == 0 && !f.printURL && !f.native) {
			alertError(err.Error())
		} else {
			fmt.Fprintln(os.Stderr, "LinkFlow:", err)
		}
		os.Exit(1)
	}
}
