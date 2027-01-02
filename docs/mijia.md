# 小米路由器 4 与米家联动

[返回项目](../README.md) · [网络接入](network.md)

**保留 OpenWrt 或 ImmortalWrt 时，LinkFlow 可以打开路由器管理页，也可以选配加速开关。目前没有验证过能恢复小米路由器 4 原生米家卡片的办法。** 默认安装不会注册或绑定第三方账号，也不会连接巴法云。

## 为什么米家搜不到这台路由器

[小米路由器 4 的产品规格](https://www.mi.com/miwifi4/specs)列出 MiWiFi ROM。小米的[路由器绑定指南](https://www.mi.com/service/miwifi/wifiapp)提供了为早期型号手动选择通用路由器的流程。这个入口仍要求路由器端完成绑定。换成独立的 OpenWrt 系统后，仅改 Wi-Fi 名称、开启蓝牙或用同一小米账号登录，无法补齐原厂服务。

| 路线 | 能得到什么 | 限制 |
| --- | --- | --- |
| [MiWiFi for Home Assistant](https://github.com/dmamontov/hass-miwifi) | 在 Home Assistant 中管理运行 MiWiFi 的设备 | 依赖固件接口，不能把任意 OpenWrt 系统变成原厂设备 |
| [小米 IoT 个人开发](https://iot.mi.com/v2/new/doc/resources-and-services/personal-developer/overview?keywords=aiot&rank=44) | 用平台预置模板开发设备，按开发流程调试 | 需要开发者资质及调试环境，普通账号无法据此签发原厂 R4 身份 |
| [openwrt-mihome-wol](https://github.com/Pil0tXia/openwrt-mihome-wol) | 把第三方开关指令交给 OpenWrt，在本地执行设备联动 | 适合开关动作，无法管理路由器的 Wi-Fi、固件和终端列表 |

如果将来必须使用原厂卡片，先向小米核实具体硬件版本、地区和固件的支持情况，再评估恢复官方固件的代价。原有网络认证、分流和驱动修复可能需要重建。LinkFlow 不写固件或修改启动分区。

## 只使用当前路由器

在「偏好设置」保存路由器的局域网管理地址，随后点「路由管理」打开管理页。该设备需要能访问相应私网。LinkFlow 不保存 LuCI 管理密码，也不会把管理页暴露到公网。

## 可选的米家开关

**不希望绑定第三方账号时，停在这里即可。** 开关用于把多路加速切到一台指定设备。关闭开关时，只有此前由同一次开关操作接管的选择才会尝试恢复。手动切换优先。目标离线、状态失效或程序重启后，可能需要手动恢复。

1. 先在本组主机上手动切换并确认加速可用。在目标设备详情复制设备 ID，也可在主机执行 `linkflow status` 查看 `Devices`。网关和连接它的终端共用网关设备 ID。
2. 自行决定是否开通巴法云。按[米家接入指南](https://cloud.bemfa.com/v2/docs/start/mi.html)创建以 `006` 结尾的独立开关主题。只将它用于 LinkFlow，避免其他设备接收同一主题。
3. 在组主机的私有目录新建 `switch.json`。以下为**未启用**示例。给 `Broker` 填写控制台分配的 `.bemfa.com` 主机名，不带协议和端口。填入准确的目标 ID。把 UID 保存在私有文件中或使用环境变量 `LINKFLOW_BEMFA_UID`，请勿发给其他成员。Linux 和 macOS 需设置文件权限 `600`，Windows 仅向当前用户开放读取。
4. 确认准备使用后，将 `Enabled` 改为 `true`。退出同一数据目录下的旧进程，再用 `linkflow -bemfa-file /path/to/switch.json` 启动。Windows 使用 `linkflow-cli.exe`，macOS 使用应用程序包里的 `Contents/MacOS/LinkFlowCore`。在「偏好设置 → 米家开关」查看连接状态。
5. 需要手机联动时，按巴法云指南在米家「我的 → 其他平台设备」里添加巴法。同步和可用操作取决于地区、账号和平台支持。有[社区用户反馈](https://github.com/larry-wong/bemfa/issues/56)只能通过小爱控制，米家首页卡片并无保证。
6. 停用时先手动确认加速目标。退出后不带 `-bemfa-file` 重新启动，或把 `Enabled` 改回 `false` 后重启。若已授权第三方，还可在米家端取消关联。

```json
{
  "Enabled": false,
  "Broker": "",
  "Topic": "linkflow006",
  "Target": "",
  "UID": ""
}
```

传输采用[巴法云 MQTT 加密端口 9503](https://cloud.bemfa.com/docs/src/mqtt.html)。实现只接受指定主题的 `on` 与 `off`，忽略保留消息、标记为重复的消息和其他内容。实际状态按[开关协议](https://cloud.bemfa.com/docs/src/device-messages/switch.html)发到 `主题/up`。调试时请使用独立主题。第三方能看到开关状态。切勿将 UID、本地配对凭据或连接码提交到仓库。

## 验证范围

测试使用本地临时 TLS 消息服务器，覆盖连接拒绝、订阅拒绝、开关确认、延迟关闭、手动切换、重复消息与错误消息。测试不会连接真实米家或巴法云。真实账号同步及米家界面的可见性需要账号所有者实际授权才能确认。
