# LinkFlow quick start

[Download LinkFlow](https://github.com/mouseshuo/LinkFlow/releases/latest) · [README](../README.md) · [中文](quick-start.md)

**One private device group per person.** Your computer acts as the host for your own devices using one-time QR codes and connection codes—no LinkFlow accounts, passwords, bulk account handouts or public servers, and no third-party connections by default.

Upgrading both the host and members to **3.2.0** preserves existing paired device credentials for automatic reconnection. LinkFlow accounts and password sign-in have been removed; old accounts are no longer accepted for sign-in, and new devices join with a one-time QR or connection code from the host.

## 1. Start your host and generate a QR code

1. Choose a computer that stays online and runs LinkFlow while you use the group.
2. Open **设备组 → 作为主机** (or **设备组 → 添加设备** once host listening is active).
3. Keep **允许切换加速对象** checked if the new device should be allowed to switch the accelerated target and routing mode; uncheck it for join-only access. If devices sit across isolated campus networks, set up your own private network first, then expand **高级选项** to pick a private IPv4 address and port (default `19467`) reachable by your devices.
4. Select **生成二维码** to create a single-use QR code and `lfc1.` connection code valid for 10 minutes. Keep it private; you can invalidate an unused code anytime with **撤销连接码**.

## 2. Join from your phone or another computer

Open **设备组 → 加入设备组** on the member device:

- **Scan or paste.** Tap **扫一扫** on Android to scan the host QR code, or paste the full connection code on another computer.
- **Enable sharing only when needed.** Check **共享本机出口** if this device should contribute bandwidth (off by default; you can also turn it on manually later), then select **连接设备组**.

Paired members pin the host certificate and store a revocable device token so they reconnect automatically next time. If pairing fails, verify that the host is online, the private network is reachable, and the 10-minute single-use code has not expired. When a host’s IP changes on the same network adapter and private subnet, paired LAN members automatically rediscover it and verify the pinned certificate. If you switch adapters or networks, use **设备组 → 更换主机地址** on the host; cross-network devices may need a new QR code. When no devices are paired, **设备组 → 关闭监听** closes the pairing listener.

## 3. Share connections and pick a device

Development builds offer two options on **总览**. **指定设备** pins a single receiver. **空闲互助** selects one receiver with sustained demand and uses only idle members that have opted in to sharing. Active transfers delay automatic switching. Restarting the host returns to manual selection. The steps below describe release 3.4.2.

Each device completes its own campus or ISP authentication independently. Test each uplink separately. A single campus account may share one bandwidth cap across devices, so extra adapters or devices may not increase speed.

- **Members** offer bandwidth only after you manually enable **偏好设置 → 共享本机出口** (off by default).
- **Hosts with multiple uplinks** can select up to four independent adapters under **偏好设置 → 主机出口 → 选择网卡**. Leave all unchecked for the system default route.
- **Switch targets** from the host or an authorized member via **网络总览 → 切换设备**, pick an online device and select **确认切换**. Only one device is accelerated at a time. On a host with the optional unified scheduling adapter, use **添加设备** to add a new member to the same group. Sharing remains optional.

## 4. Download on the selected device

Each connection uses one uplink. Concurrent connections can use several. Check 网络出口 for traffic.

Check 文件分段来源 to see which devices delivered bytes for a specific file. If an exit only resolves a site to synthetic addresses in `198.18.0.0/15`, expand 虚拟地址兼容 for a manual HTTPS download. This opt-in setting lets an exit try a public address already used for a verified HTTPS response for that file. It applies only to the current transfer. The original hostname, certificate checks and system DNS settings stay in place. Update all devices to 3.2.0.

- **Built-in downloader (多路下载).** Wait for 本机已加速, paste a public HTTP or HTTPS file URL and select 开始下载. It ignores browser sessions and tries a single connection if byte ranges or file version checks are unavailable. The standalone downloader uses the current system network.
- **Other apps.** Copy the address and port from 偏好设置 → 本机代理 into the app’s HTTP or SOCKS5 proxy settings. Only configured apps use this proxy. It supports public IPv4 destinations on TCP ports 80, 443, 8080 and 8443.

## Pause, quit or revoke access

- **Pause** with 网络总览 → 恢复原网络. Before quitting, remove the proxy from your apps, then select 偏好设置 → 退出汇流.
- **Leave** with **设备组 → 退出设备组** or **偏好设置 → 退出设备组** on a member device to clear its local pairing credentials and stop sharing. Online members notify the host automatically; after an offline leave, remove the old entry on the host.
- **Revoke access** with **撤销连接码** for an unused invitation, or remove a paired device on the host under **设备组 → 移除** (or **更多操作 → 移除设备**). Its device token is revoked immediately, and rejoining requires a newly generated QR or connection code.
