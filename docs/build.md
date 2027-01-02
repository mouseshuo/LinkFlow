# 构建与测试

[返回项目](../README.md) · [安全与隐私](../SECURITY.md)

从项目根目录运行命令。Go 模块要求 1.25 或更高版本，发布构建使用 Go 1.26.12 和 Python 3.14。测试使用临时目录和本机环回连接，不需要真实路由器、米家或校园网账号。

## 本地开发

```sh
go mod download
go mod verify
go test -count=1 -timeout 180s ./...
go vet ./...
go run .
```

使用支持竞态检测的本机工具链时，可额外执行 `go test -race -timeout 180s ./...`。Windows 需要相应的 C 工具链。测试多个客户端时，为每个进程分配独立的数据目录和代理端口。

```sh
go run . -data-dir ./build/host -proxy 0 -name Studio
go run . -data-dir ./build/guest -proxy 0 -name Notebook
```

浏览器扩展的逻辑测试使用 Node.js 20 或更高版本，不需要安装依赖。

```sh
cd browser-extension
node --test
```

## Windows、Linux 和 OpenWrt

```sh
python scripts/package.py
```

需要 Python 3.10 或更高版本。脚本将 Go 客户端交叉编译为 Windows x64、Windows ARM64、Linux x64、Linux ARM64 和 Linux MIPS 小端软浮点。桌面控制台的静态资源和扩展运行文件直接嵌入程序。打包时按清单加入使用说明、许可证和第三方声明，输出到 `dist`。

只构建一个目标时，可以执行 `python scripts/package.py --target windows-amd64`，其他目标名称见 `--help`。Windows 图标通过 `go run github.com/akavel/rsrc@v0.10.2` 写入资源。也可将 `LINKFLOW_RSRC` 设为已安装的同版本可执行文件位置。普通 `go build .` 不依赖此图标工具。

## macOS

在装有 Xcode 命令行工具、Swift 编译器和 macOS SDK 的 Mac 上执行以下命令。

```sh
sh scripts/build-mac.sh
./build/macos/LinkFlow.app/Contents/MacOS/LinkFlow --self-test
```

Swift 外壳使用原生窗口、菜单栏和 WKWebView。构建脚本同时生成 arm64 与 x86_64，再用 `lipo` 合并核心及外壳，检查应用包并创建本地签名。`build/macos/LinkFlow-macOS-universal.zip` 是分发文件。自检使用隔离配置，不加入用户已有的设备组。

## Android

使用 JDK 21、Android SDK Platform 36、Build Tools 36.0.0、NDK r29（`29.0.14206865`）及 Go。将 `JAVA_HOME` 和 `ANDROID_HOME` 指向安装目录。NDK 如位于非默认路径，请设置 `ANDROID_NDK_HOME`。脚本直接调用 SDK 工具，不依赖 Android Studio 或 Gradle。

```sh
python scripts/build-android.py --debug
```

首次运行会从 Maven Central 获取 ZXing core 3.5.4，校验 SHA-256 后再编译。输出的 `build/android/LinkFlow-debug.apk` 由本地调试密钥签名。调试包与正式包签名不同，不能覆盖安装。卸载前请先导出已下载的文件。

发布者需要在仓库外单独保管[Android 签名密钥](https://developer.android.com/studio/publish/app-signing)，设置 `LINKFLOW_KEYSTORE`、`LINKFLOW_ALIAS` 和 `LINKFLOW_KEY_PASSWORD`，然后运行 `python scripts/build-android.py`。脚本生成 arm64-v8a 和 x86_64 两套原生库，打包为一个 APK，执行签名验证与 16 KiB 对齐检查。不要把密钥、环境变量值或本机 SDK 路径提交到仓库。

## 完整分发

将 macOS 通用压缩包和 Android 正式 APK 放在各自的默认输出目录。执行 `python scripts/package.py --complete` 生成八个分发文件和 `SHA256SUMS.txt`。发布前从新目录解压验证，核对文件名、架构、版本、SHA-256 与签名。只分发校验表列出的文件及校验表本身。

## 验证范围

3.2.0 移除账号、密码登录与批量发号后，本地 Go 自动化测试覆盖 10 分钟一次性连接码与二维码生成、过期与单次使用校验、未使用连接码撤销、控制权限与仅接入成员的状态隔离、成员移除与关闭监听、旧版配置升级保留已配对成员凭据并清理废弃账号字段、同网段按主机设备 ID 发现与固定证书重连、冲突响应拒绝，以及本机控制台单次会话票据与退役接口拒绝。

下表汇总本地测试及 3.1 系列跨平台环境的已验证范围与已知限制（未针对未列出的实体硬件虚构新结论）：

| 环境 | 已验证内容 | 保留限制 |
| --- | --- | --- |
| Windows x64 | 桌面控制台、主机配对与二维码数据、手动换址、设备选择、下载、文件校验、兼容控制和扩展本机通信 | Windows ARM64 已交叉编译，尚未在对应硬件上运行 |
| macOS Apple 芯片 | Go 竞态检查、双架构构建、签名结构、WKWebView 启动、自检与跨设备共享 | Intel 已编译，未在 Intel 硬件上运行。应用未公证 |
| Android 15 x86_64 专用模拟器 | 配对入组、重启重连、记住代理端口、切换接收设备、双出口文件接收和系统文件导出 | arm64 已构建，未用实体手机验证相机对焦、后台保活及厂商节电策略 |
| OpenWrt 24.10.8 隔离虚拟机 | x86-64 和 MIPS 小端启动，真实 nftables 应用、共享出口排除、更新、租约失效和规则清理 | 不代表所有型号、剩余内存或现有防火墙组合。Linux ARM64 已交叉编译 |
| 消息开关 | 本机 TLS 消息服务器下的指令解析、状态确认和回退 | 没有绑定真实小米或巴法云账号 |

本地回归另覆盖并发转发、旧设备撤销、重新入组、心跳、半关闭、慢启动与恢复失败。公网速度取决于下载源和各出口，测试结果不能作为固定速率承诺。

3.1.2 引入的逐站点 DNS 重试、虚拟地址兼容和单次下载隔离测试继续保留：自动测试分别在主机和成员上模拟只返回虚拟地址的解析器，使用环回 HTTPS 服务器验证原始站点名称、文件内容、连接归属和关闭选项后的行为；此前在 3.1.2 验证中，Android 模拟器从 Windows 和 macOS 出口下载同一发布包，两种设置下的 SHA-256 均与原包一致。

三台隔离的 OpenWrt x86-64 虚拟机分别充当主机、网关和下游设备。测试只使用虚拟局域网内的固定文件。启用网关前，下游设备的文件来自网关。选中网关后，六次独立下载由主机和网关各完成三次，每次校验文件摘要。关闭加速后，汇流规则表消失，下游后续两次下载恢复原路径。

**OpenWrt MIPS 小端包仍属实验性支持。** 网关规则和清理测试通过。在一台单核 MIPS 虚拟机同时运行四个节点时，曾观察到长停顿和心跳超时。按指令计时的虚拟机曾通过全套转发测试，后续复测也出现过 SOCKS5 和 CONNECT 超过测试时限的情况。混合架构虚拟局域网也出现过连接超时。上述结果无法验证低内存实体路由器的吞吐量或长期稳定性。建议使用独立电脑作为组主机，部署网关前核对目标硬件并在隔离网络测试。
