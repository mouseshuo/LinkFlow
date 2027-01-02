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
  <img alt="LinkFlow 3.2 桌面端显示两台已配对的设备和两个可用出口" src="docs/images/dashboard.png">
</picture>

LinkFlow 在一台常开的电脑上作为主机管理你的设备组。其他电脑或 Android 设备通过 10 分钟内有效的一次性二维码或连接码加入。选中一台设备后，可以把它的多个下载连接分配给已手动开启共享的设备。首次配对后会自动重连。

**3.4.3 在「总览」提供两种选择。** 「指定设备」固定一台接收端。「空闲互助」在确认现有传输结束后，自动为一台需求较大的设备调配已共享的空闲出口。已有设备组默认沿用手动选择。旧主机和不支持互助的系统服务仍可手动指定设备。详见[选择接收端和协助设备](docs/network.md#选择接收端和协助设备)。

**免费自用，无需部署公网服务。** 每个人在自己的主机上管理设备，不设 LinkFlow 账号或密码。校园网认证由每台设备自行完成，LinkFlow 不需要校园网密码。配置了统一调度的 Windows 主机可以在原有设备上直接扫码添加成员。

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

<img src="docs/images/connect.png" alt="在设备组中选择作为主机或加入设备组" width="800">

### 在应用内更新

从 **3.3.2** 起，Android 打开应用或返回前台时自动检查正式版。同一页面内，检查成功后 5 分钟内不会自动重复查询。失败后会在前台等待 30 秒重试一次。同一新版每 24 小时最多自动提醒一次。扫码、配对等对话框关闭后才显示提醒。点「下载更新」才会下载 APK，安装仍需本人确认。

从 **3.3.0** 开始，打开「更多操作 → 检查更新」或「偏好设置 → 软件更新」。汇流按本机平台查找 GitHub 正式版。确认下载后，应用会核对文件大小和 SHA-256。Windows 可安装并重启，Android 由系统安装器确认，macOS、Linux 和 OpenWrt 需手动解压下载好的文件。旧版需要先安装一次 3.3.0 或更高版本。

### 一个设备组

从 **3.4.0** 起，在已接入[兼容系统调度服务](docs/network.md#已有系统加速服务)的主机点「添加设备」，其他设备扫码后直接出现在同一份名单里。已配对的手机无需重新扫码。选「切换设备」指定接收端。设备数和出口数可以不同，手机默认不共享流量，离线成员也会保留。

### 手机扫码

从 **3.3.1** 起，已建组的 Windows 主机可选择「设备组 → Wi-Fi / 5G 跨网码」。主机需要安装并连接支持 [Funnel](https://tailscale.com/docs/features/tailscale-funnel) 的 Tailscale，手机只装新版 LinkFlow 即可。主机确认后才开放独立的跨网入口，手机扫一次码，换网后自动重连。Funnel 有带宽限制，跨网连接不保证提速。详见[跨网配对](docs/quick-start.md#跨网配对)。

普通码仍然可用。如果主机使用 Tailscale，手机可以连接同一路由器的 Wi-Fi，在主机「设备组 → 添加设备」中选择「同一局域网」并生成新码。新入口只接受所选网段的连接，已配对电脑保留原地址。使用移动数据时，请先连接主机所在的虚拟专网，再扫对应专网的二维码。

已有设备建议将主机和成员都升级到 **3.4.3**。升级保留原有成员配对凭据。3.2.0 只接受主机发出的一次性二维码或连接码。从 3.2.1 起，多路下载会复用首个请求确认的临时下载地址，适用于每次访问都会重新生成链接的发布站点。如果「多路下载」提示某条线路仅返回虚拟地址，可为这一次 HTTPS 下载开启[虚拟地址兼容](docs/network.md#仅一个站点无法使用某条出口)。

1. **作为主机开启配对。** 在常开的电脑上打开「设备组 → 作为主机」，按需保留「允许切换加速对象」权限并在「高级选项」确认私网地址，点击「生成二维码」。二维码与连接码单次有效、10 分钟内可用，未使用的码可随时撤销。
2. **加入其他设备。** 在成员设备打开「设备组 → 加入设备组」，使用 Android 版「扫一扫」扫描二维码，或粘贴连接码后点击「连接设备组」。普通码要求设备间能通过私网互访，跨网码使用主机的 Funnel 入口。首次配对后会自动重连。
3. **手动开启共享。** 成员默认不共享出口；需要贡献带宽时，可在加入时勾选或在「偏好设置」中手动开启「共享本机出口」。主机也可以选择多张独立网卡。
4. **选定接收设备。** 在主机或有控制权限的成员上，打开「总览 → 指定设备」选择这次要下载的设备。等待接入成功，在该设备的「多路下载」粘贴公开直链。
5. **检查结果与撤销权限。** 在「网络出口」看实际接收量。「多路下载」会列出各出口收到的文件数据，完成后可复制 SHA-256。主机可随时移除已配对设备以撤销访问。切换目标或结束共享会中断相关连接。

<details>
<summary>查看文件分段来源和 Android 模拟器截图</summary>

<p align="center"><img src="docs/images/download-sources.png" alt="下载完成后按文件内容统计两个出口收到的字节数" width="810"></p>
<p align="center">
<img src="docs/images/android-devices.png" alt="Android 设备列表" width="300">
<img src="docs/images/android-download.png" alt="Android 接收文件，使用两个可用出口" width="300">
</p>
</details>

## 能提速多少

LinkFlow 按连接选出口。**一条已经建立的 TCP 连接只走一条线路。** 支持范围请求且文件版本可验证的公开直链，可以被内置下载器拆成多个连接。普通浏览器和 Steam 能否同时使用多个出口，取决于应用是否已接入以及实际新建的连接数。多个设备共享同一个限速账号、同一条宽带、拥挤的 Wi-Fi 或低速中转时，总速度可能没有改善。

- [网络接入与故障排查](docs/network.md)介绍本机代理、独立 Chrome 窗口、Clash Verge、Steam、Linux 网关与可选的已配对系统加速功能。
- [快速上手](docs/quick-start.md)说明如何作为主机生成二维码、加入设备组、检查线路、退出和撤销配对。
- [浏览器右键下载](browser-extension/README.md)说明自动接管条件、下载管理权限与恢复流程。
- [米家和路由器](docs/mijia.md)说明可选开关、原厂管理卡片与第三方服务的区别。开关默认关闭。
- [安全与隐私](SECURITY.md)说明凭据、数据范围与报告问题的方式。

## 开发与许可

需要 Go 1.25 或更高版本。在项目根目录执行 `go test ./...` 和 `go run .`。Android、macOS 应用和发布包构建步骤见[开发说明](docs/build.md)。

本项目以 [MIT 许可证](LICENSE)发布，包含来自 CampusTurbo 的可复用代码。第三方组件遵循[各自的许可证](THIRD_PARTY_NOTICES.txt)。本仓库包含通用跨平台客户端和兼容控制接口，不分发个人网络配置、校园网凭据、厂商固件或系统代理驱动。
