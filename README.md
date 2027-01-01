<p align="center"><img src="web/logo.svg" width="78" alt="LinkFlow"></p>
<h1 align="center">汇流 LinkFlow</h1>
<p align="center"><b>把自己的设备连成一组，让选中的设备通过多条线路下载。</b></p>
<p align="center">
  <a href="https://github.com/mouseshuo/LinkFlow/releases/latest">下载安装包</a> ·
  <a href="docs/quick-start.md">快速上手</a> ·
  <a href="docs/quick-start.en.md">English guide</a> ·
  <a href="docs/network.md">网络接入</a> ·
  <a href="docs/build.md">从源码构建</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/dashboard-dark.png">
  <img alt="LinkFlow 桌面端在实际下载时显示 Windows 与 macOS 两个出口的接收速率" src="docs/images/dashboard.png">
</picture>

LinkFlow 在一台常开的电脑上管理你的设备组。其他电脑或 Android 设备通过账号、二维码或一次性连接码加入。选中一台设备后，可以把它的多个下载连接分配给愿意共享带宽的设备。首次配对后会自动重连。

**免费自用，无需部署公网服务。** 每个人有自己的主机、账号和设备。可以给同学批量生成初始账号，发号人不会自动加入同学的组。校园网认证由每台设备自行完成，LinkFlow 不需要校园网密码。

## 下载

| 系统 | 安装包 | 启动方式 |
| --- | --- | --- |
| Windows | [x64](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-Windows-x64.zip) · [ARM64](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-Windows-arm64.zip) | 解压后打开 `LinkFlow.exe`。命令行版为 `linkflow-cli.exe` |
| macOS 13 及以上 | [Apple 芯片与 Intel 通用版](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-macOS-universal.zip) | 将 `LinkFlow.app` 拖入「应用程序」并打开 |
| Android 8 及以上 | [APK，arm64-v8a 与 x86_64](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-Android.apk) | 安装后打开「LinkFlow 汇流」，使用系统 WebView |
| Linux | [x64](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-Linux-x64.tar.gz) · [ARM64](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-Linux-arm64.tar.gz) | 解压后运行 `./linkflow`，无图形环境可用 `-headless` |
| OpenWrt | [MIPS 小端软浮点，实验版](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-OpenWrt-mipsle.tar.gz) | 解压后按[网关说明](docs/network.md#linux--openwrt-网关)接入。程序包不可刷入固件 |
| Chrome / Edge | [可选扩展](https://github.com/mouseshuo/LinkFlow/releases/latest/download/LinkFlow-Browser-Extension.zip) | 桌面版内置了扩展文件。打开「多路下载 → 设置扩展」可直接准备 |

请先核对 [SHA-256 校验表](https://github.com/mouseshuo/LinkFlow/releases/latest/download/SHA256SUMS.txt)。Windows 便携版未签名。macOS 使用本地签名，未做 Apple 公证，首次打开可能出现系统提示。确认来源和校验值后，可参考 [Apple 的说明](https://support.apple.com/zh-cn/guide/mac-help/mh40616/mac)。Android 发布包使用项目独立签名。详细构建要求和验证范围见[构建与测试](docs/build.md)。

## 第一次使用

已有设备建议将主机和成员都升级到 **3.1.2**，升级时保留原配对。某个站点解析失败时，其他站点仍可使用该出口。如果「多路下载」提示某条线路仅返回虚拟地址，可为这一次 HTTPS 下载开启[虚拟地址兼容](docs/network.md#仅一个站点无法使用某条出口)。

1. **在自己的电脑建组。** 选择「登录 / 建组 → 在此设备建组」，设置账号与独立密码。也可粘贴收到的账号信息，先把初始密码换成只有自己知道的密码。
2. **加入第二台设备。** 用 Android 扫描主机二维码，或者在另一台设备登录同一 LinkFlow 账号。两台设备需要能通过私网互访。自动发现失败时可手动填地址。
3. **让其他设备贡献带宽。** 在成员设备的「偏好设置」中开启「共享本机出口」。主机也可以选择多张独立网卡。
4. **选定接收设备。** 在「网络总览 → 切换设备」选择这次要下载的设备。等待接入成功，在该设备的「多路下载」粘贴公开直链。
5. **检查结果。** 在「网络出口」看实际接收量。「多路下载」会列出各出口收到的文件数据，完成后可复制 SHA-256。切换目标或结束共享会中断相关连接。

<details>
<summary>查看配对窗口和 Android 模拟器截图</summary>

<p align="center"><img src="docs/images/connect.png" alt="在第一台电脑上建组，在其他设备上扫码或登录" width="810"></p>
<p align="center"><img src="docs/images/download-sources.png" alt="下载完成后按文件内容统计两个出口收到的字节数" width="810"></p>
<p align="center">
<img src="docs/images/android-devices.png" alt="Android 设备列表" width="300">
<img src="docs/images/android-download.png" alt="Android 接收文件，使用两个可用出口" width="300">
</p>
</details>

## 能提速多少

LinkFlow 按连接选出口。**一条已经建立的 TCP 连接只走一条线路。** 支持范围请求且文件版本可验证的公开直链，可以被内置下载器拆成多个连接。普通浏览器和 Steam 能否同时使用多个出口，取决于应用是否已接入以及实际新建的连接数。多个设备共享同一个限速账号、同一条宽带、拥挤的 Wi-Fi 或低速中转时，总速度可能没有改善。

- [网络接入与故障排查](docs/network.md)介绍本机代理、独立 Chrome 窗口、Clash Verge、Steam 与 Linux 网关。
- [课题组快速上手](docs/quick-start.md)说明如何分别发放账号、检查线路、退出和撤销配对。
- [浏览器右键下载](browser-extension/README.md)说明自动接管条件、下载管理权限与恢复流程。
- [米家和路由器](docs/mijia.md)说明可选开关、原厂管理卡片与第三方服务的区别。开关默认关闭。
- [安全与隐私](SECURITY.md)说明凭据、数据范围与报告问题的方式。

## 开发与许可

需要 Go 1.25 或更高版本。在项目根目录执行 `go test ./...` 和 `go run .`。Android、macOS 应用和发布包构建步骤见[开发说明](docs/build.md)。

本项目以 [MIT 许可证](LICENSE)发布，包含来自 CampusTurbo 的可复用代码。第三方组件遵循[各自的许可证](THIRD_PARTY_NOTICES.txt)。本仓库包含通用跨平台客户端和兼容控制接口，不分发个人网络配置、校园网凭据、厂商固件或系统代理驱动。
