# LinkFlow quick start

[Download LinkFlow](https://github.com/mouseshuo/LinkFlow/releases/latest) · [README](../README.md) · [中文](quick-start.md)

**One private account and group per student.** Your computer hosts your group. LinkFlow needs no public account server and connects to no third-party services by default.

## 1. Create your group

Admins can generate accounts offline under Settings (偏好设置) → 批量生成账号. Use 复制这一份 to send each student their own details privately. Finish with 完成并清除.

1. Choose a computer that can stay online and run LinkFlow whenever you use the group.
2. Select 登录 / 建组 → 在此设备建组 → 粘贴收到的账号信息 to paste your details. The sender can see the initial password. **Replace it before creating the group** with a unique password of at least 10 characters. Keep your campus password separate.
3. If devices are on different networks or campus Wi-Fi isolates them, set up your own private network first. Under 高级选项, choose a host address all devices can reach. Select 建组并显示连接码.

## 2. Add your phone or another computer

Open 登录 / 建组 on the new device.

- **Scan or paste a code.** Choose 连接已有设备组. Use 扫一扫 on Android to scan the host’s QR code, or paste the full code. Select 连接设备组. Keep codes private. Each works once within 10 minutes. Get another on the host under 账号管理 → 连接新设备.
- **Sign in.** Choose 登录 LinkFlow 账号, enter your account and group password, then select 登录并连接. LinkFlow searches the local network automatically.

No host or multiple matches? Find your host’s address under 账号管理 → 组设置. On the sign-in screen, expand 找不到主机？手动填写地址 and enter its private IPv4 address and port (default 19467). If that fails, check host availability, network connectivity and credentials.

Allow extra time for verification on slower devices. For the longer sign-in window, update both the host and the new device to 3.1.1 or later. A one-time code is also available from the host. If you switch networks, use 账号管理 → 组设置 → 更换主机地址 to select a reachable address.

## 3. Share connections and pick a device

Each student signs in to the campus network independently. Test each uplink separately. A campus account may share one bandwidth cap across devices, so extra adapters or devices may not increase speed.

- **Members** can offer bandwidth under 偏好设置 → 共享本机出口. Sharing is off by default.
- **Hosts with several campus adapters** can select up to four independent uplinks under 偏好设置 → 主机出口 → 选择网卡. Leave all unchecked for the system default.
- **Switch manually** under 网络总览 → 切换设备. Choose an online device and select 确认切换. Only one device at a time gets acceleration.

## 4. Download on the selected device

Each connection uses one uplink. Concurrent connections can use several. Check 网络出口 for traffic.

Check 文件分段来源 to see which devices delivered bytes for a specific file. If an exit only resolves a site to synthetic addresses in `198.18.0.0/15`, expand 虚拟地址兼容 for a manual HTTPS download. This opt-in setting lets an exit try a public address already used for a verified HTTPS response for that file. It applies only to the current transfer. The original hostname, certificate checks and system DNS settings stay in place. Update all devices to 3.1.2 or later.

- **Built-in downloader (多路下载).** Wait for 本机已加速, paste a public HTTP or HTTPS file URL and select 开始下载. It ignores browser sessions and tries a single connection if byte ranges or file version checks are unavailable. The standalone downloader uses the current system network.
- **Other apps.** Copy the address and port from 偏好设置 → 本机代理 into the app’s HTTP or SOCKS5 proxy settings. Only configured apps use this proxy. It supports public IPv4 destinations on TCP ports 80, 443, 8080 and 8443.

## Pause, quit or revoke access

- **Pause** with 网络总览 → 恢复原网络. Before quitting, remove the proxy from your apps, then select 偏好设置 → 退出汇流.
- **Leave** with 偏好设置 → 退出设备组 on a member device to clear its group credentials and stop sharing.
- **Revoke access** on the host under 偏好设置 → 账号管理 → 移除. Anyone with the password can sign back in. If exposed, change it with 修改组密码. Devices added by account or the group’s default code should leave and sign in again.
