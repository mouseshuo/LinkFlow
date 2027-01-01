"use strict";
let confirmHandler = null,
  handouts = [],
  lastLink = "",
  clipboardSlot = "",
  dialogType = "",
  startCountdown = 0;
function dialog(title, content, buttons = "", kind = "") {
  dialogType = kind;
  confirmHandler = null;
  modal.className = kind;
  modal.innerHTML = `<div class="dialog-title"><h2 id="modal-title">${esc(title)}</h2><button class="iconbtn" data-act="close" aria-label="关闭">${icon("close")}</button></div><div class="dialog-body">${content}<p id="account-progress" class="hint" role="status" hidden></p><div id="form-error" role="alert"></div></div>${buttons ? `<div class="dialog-foot">${buttons}</div>` : ""}`;
  if (!modal.open) modal.showModal();
  modal.scrollTop = 0;
  const focus = modal.querySelector("[autofocus]");
  if (focus) setTimeout(() => focus.focus({ preventScroll: true }), 30);
}
const hint = (t) => `<p class="hint">${esc(t)}</p>`;
function laneDNSHint(l) {
  const reason = dnsIssues.get(l.DNSIssue);
  return reason ? cardRow("近期站点解析 · " + reason, dnsScope) : "";
}
const formField = (label, id, placeholder = "", value = "", type = "text", max = 128, other = "") =>
  `<label class="field">${esc(label)}<input type="${type}" id="${id}" placeholder="${esc(placeholder)}" value="${esc(value)}" maxlength="${max}" autocomplete="${type === "password" ? "new-password" : "off"}" spellcheck="false" ${other}></label>`;
const checkBox = (id, title, text, checked = false) =>
  `<label class="checkfield"><input type="checkbox" id="${id}" ${checked ? "checked" : ""}><span><b>${esc(title)}</b><small>${esc(text)}</small></span></label>`;
const cancel = () => btn("close", "取消", "", "secondary");
const foot = (op, label, ico = "", value = "") => cancel() + btn(op, label, ico, "primary", value);
const value = (id) => $("#" + id)?.value || "";
const checked = (id) => $("#" + id)?.checked === true;
function confirmAction(title, body, label, fn, risky = false) {
  dialog(title, hint(body), cancel() + btn("ok", label, "", risky ? "danger solid" : "primary"));
  confirmHandler = fn;
}
function option(op, ico, title, sub, val = "", disabled = false) {
  return `<button class="choice" data-act="${op}" data-value="${esc(val)}" ${disabled ? "disabled" : ""}><span class="platform">${icon(ico)}</span><span><b>${esc(title)}</b><small>${esc(sub)}</small></span>${icon("arrow", 15)}</button>`;
}
function suitableAddresses() {
  const rank = (x) => {
    if (/^(?:wlan|wi-?fi|en0|eth0|br-lan|无线|以太网$)/i.test(x.Name)) return 0;
    if (/^100\./.test(x.Address)) return 2;
    return /virtual|docker|vmnet|vethernet|wsl|tun|hyper|loopback/i.test(x.Name) ? 3 : 1;
  };
  return [...(S.Interfaces || [])].filter((x) => x.Private).sort((a, b) => rank(a) - rank(b));
}
function addressPicker() {
  if (S.Listen)
    return hint("本组主机地址　" + S.Listen) + `<input type="hidden" id="bindAddress" value="${esc(S.Listen)}">`;
  const addresses = suitableAddresses();
  return `<details ${addresses.length ? "" : "open"}><summary>高级选项 · ${addresses.length ? "自动选择 " + esc(addresses[0].Name) : "手动指定主机地址"}</summary>
 ${formField("本机私网地址和端口", "bindAddress", "例如 192.168.0.20:19467", addresses.length ? addresses[0].Address + ":19467" : "", "text", 30, 'list="addresses"')}
 <datalist id="addresses">${addresses.map((x) => `<option value="${esc(x.Address)}:19467">${esc(x.Name)}</option>`).join("")}</datalist>
 ${hint("同一 Wi-Fi 选择无线网卡，跨网可选择本组的 Tailscale 网卡。只接受本机私网地址。")}</details>`;
}
function readAddress() {
  return value("bindAddress").trim();
}
function scanButton() {
  return window.LinkFlowAndroid?.scan ? btn("scan", "扫一扫", "grid", "secondary") : "";
}
function pairedRows() {
  return (S.Linked || [])
    .map((d) => cardRow(d.Name, d.Online ? "在线" : "离线", btn("forget", "移除", "trash", "tiny", d.ID)))
    .join("");
}
const accountRemoval = "仅撤销通过本账号或其关联连接码加入的设备。独立配对的设备保留原权限，可在设备列表中手动移除。";
function welcome() {
  if (S.AccountName) {
    const info = `<div class="identityCard"><span class="platform">${icon("hub", 24)}</span><div><b>${esc(S.AccountName)}</b><small>${S.LocalHost ? "独立组主机" : "已登录 · " + esc(S.Name)}</small></div>${btn("copy-account", "复制账号", "copy", "tiny")}</div>`;
    if (S.LocalHost) {
      const clients = pairedRows();
      dialog(
        "我的设备组",
        info +
          option("connect", "plus", "连接新设备", "用手机扫码或在另一台电脑粘贴连接码。") +
          option("password", "shield", "修改组密码", "通过本账号或关联连接码加入的设备需重新登录。") +
          (clients ? `<h4>已配对设备</h4>${clients}` : "") +
          `<details><summary>组设置</summary>${hint("主机地址　" + (S.Listen || "上次使用的网络不可用"))}<div class="subactions">${btn("rebind-host", "更换主机地址", "link", "secondary")}${btn("close-account", "关闭账号登录", "power", "danger")}</div></details>`,
        btn("issue", "为同学生成账号", "grid", "secondary") + btn("close", "完成", "", "primary"),
      );
    } else
      dialog(
        "我的设备组",
        info +
          hint("已记住此组，下次启动会自动连接。其他设备请从组主机扫码或用此账号登录。") +
          option("leave", "power", "退出设备组", "清除本机凭据并通知主机移除本设备，离线时可在主机上手动移除。"),
        btn("close", "完成", "", "primary"),
      );
    return;
  }
  if (member()) {
    dialog(
      "当前设备组",
      hint("你通过一次性连接码加入。登录其他组前，请先退出此组。"),
      foot("leave", "退出设备组"),
    );
    return;
  }
  const able = !S.Listen && devices().length <= 1 && !classic() && !S.Bridge?.Enabled;
  const line = able
    ? option("join", "link", "连接已有设备组", "扫一扫或粘贴连接码，无需再次输入密码。") +
      option("login", "hub", "登录 LinkFlow 账号", "已有组主机？输入账号和组密码，同一网络自动查找。")
    : "";
  dialog(
    "连接你的设备",
    `<div class="welcome"><img src="/logo.svg" width="42" height="42" alt=""><div><b>LinkFlow Connect</b><small>只连接你的设备，不需要公共服务器</small></div></div>` +
      line +
      option("create", "plus", "在此设备建组", "首次使用或刚收到账号？在常开设备上建组。") +
      (able
        ? ""
        : hint(
            classic()
              ? "兼容模式下，加入的设备可以远程控制已配对的旧版主机。"
              : S.Linked?.length
                ? "如需加入其他组，请先移除已配对设备，再到偏好设置中关闭监听。"
                : S.Bridge?.Enabled
                  ? "本机已启用米家联动，暂不能加入其他组。"
                  : "本机已开启配对监听。如需加入其他组，请先在偏好设置中关闭监听。",
          )) +
      (S.Linked?.length ? `<details><summary>已配对设备 · ${S.Linked.length}</summary>${pairedRows()}</details>` : "") +
      `<div class="subactions">${btn("issue", "为同学生成账号", "grid", "linkbtn")}${btn("invite", "仅用连接码", "link", "linkbtn")}</div>`,
    "",
    "welcomeDialog",
  );
}
function accountForm(create) {
  const group = `<div class="credentials">${formField("LinkFlow 账号", "accountName", "使用发到的账号或英文账号名", "", "text", 32, 'autocapitalize="none" autofocus')}
 ${formField(create ? "设置组密码" : "组密码", "pass", "至少 10 个字符", "", "password")}</div>
 <div class="subactions">${btn("paste-login", "粘贴收到的账号信息", "copy", "linkbtn")}${btn("showpass", "显示密码", "", "linkbtn")}</div>`;
  dialog(
    create ? "在此设备创建独立组" : "登录已有设备组",
    hint(
      create
        ? "本机将作为组主机。收到初始密码后，请在建组前换成自己的密码。"
        : "请使用建组时设置的密码。同一 Wi-Fi 下会自动查找组主机。",
    ) +
      (create && S.Linked?.length
        ? hint("此前仅用连接码加入的设备会保留原权限。建组、改密或关闭账号都不会移除这些独立配对，请在设备列表中手动移除。")
        : "") +
      group +
      (create
        ? addressPicker()
        : `<details id="hostDetails"><summary>找不到主机？手动填写地址</summary>${formField("主机私网地址", "hostAddress", "组主机的局域网或 Tailscale IPv4 地址")}${hint("默认端口 19467。校园网启用设备隔离时，请使用自己的组网地址。")}</details>` +
          checkBox("share-on-join", "共享本机出口", "允许组内选中的设备使用本机带宽。默认关闭。")),
    foot(create ? "do-create" : "do-login", create ? "建组并显示连接码" : "登录并连接", create ? "plus" : "link"),
  );
}
async function pasteLogin() {
  try {
    const text = await navigator.clipboard.readText();
    const a = text.match(/^账号\s+([a-z0-9_.-]+)$/im),
      p = text.match(/^初始密码\s+([a-z0-9_-]+)$/im);
    if (!a || !p) throw Error();
    $("#accountName").value = a[1];
    $("#pass").value = p[1];
    notice($("#hostDetails") ? "请使用建组时设置的组密码" : "已填入初始密码，请换成自己的组密码");
  } catch {
    warn("请复制完整的单人账号信息，或手动填写");
  }
}
function issueForm() {
  dialog(
    "批量生成独立账号",
    hint("只在本机生成初始账号和随机密码。把每一份单独发给对应同学，由对方在自己的设备上建组。") +
      formField("账号前缀", "prefix", "例如 studio", "lab", "text", 16) +
      formField("生成数量", "amount", "", "5", "number", 3, 'min="1" max="100"') +
      hint("关闭页面后不保留密码。请提醒每位同学在建组前把初始密码换成自己的密码。"),
    foot("do-issue", "生成账号", "plus"),
  );
}
function handout(v) {
  return `LinkFlow 独立设备组\n账号 ${v.Account}\n初始密码 ${v.Password}\n\n1. 在自己的第一台电脑打开 LinkFlow，选择「登录 / 建组 → 在此设备建组」。\n2. 粘贴这份信息，请把初始密码换成自己的密码再建组。\n3. 其他设备用「连接已有设备组」扫码，或用同一账号和新密码登录。\n下载 https://github.com/mouseshuo/LinkFlow/releases/latest`;
}
function showIssued() {
  dialog(
    "单独分发给每位同学",
    hint("已生成 " + handouts.length + " 份。每次只复制一份，避免把整组密码发到群里。") +
      `<div class="issued">${handouts.map((v, i) => `<div><span><b>${esc(v.Account)}</b><small id="given-${i}">初始密码已隐藏</small></span>${btn("copy-one", "复制这一份", "copy", "secondary", String(i))}</div>`).join("")}</div>`,
    btn("issue", "重新生成", "", "secondary") + btn("close", "完成并清除", "", "primary"),
    "issuedDialog",
  );
}
function joinForm() {
  dialog(
    "连接已有设备组",
    hint("在组主机的「连接新设备」中生成一次性连接码。确认来源后再加入。") +
      `<label class="field">连接码<textarea id="invite-code" maxlength="4096" spellcheck="false" placeholder="粘贴 lfc1. 开头的连接码" autofocus></textarea></label>
 <div class="subactions">${scanButton()}${btn("paste-code", "粘贴连接码", "copy", "linkbtn")}</div>` +
      checkBox("share-on-join", "共享本机出口", "允许组内选中的设备使用这台设备的带宽。"),
    foot("do-join", "连接设备组", "link"),
    "joinDialog",
  );
}
function inviteForm() {
  if (member()) {
    welcome();
    return;
  }
  dialog(
    "连接新设备",
    hint("为自己的设备生成一次性连接码，10 分钟内有效。请勿转发给其他组。") +
      checkBox("manage-invite", "允许切换加速对象", "受信任的设备可以选择组内目标、调整模式和调度。", true) +
      addressPicker(),
    foot("do-invite", "生成二维码", "grid"),
  );
}
async function newLink(address = S.Listen, manage = true) {
  const r = await action("invite", { Address: address, Manage: manage }, "", true);
  if (!r) return;
  lastLink = r.Value;
  dialog(
    "连接新设备",
    `<div class="qr">
 ${r.QR ? `<img src="${r.QR}" alt="LinkFlow 一次性连接码" width="216" height="216">` : ""}
 <b>${manage ? "连接自己的设备" : "仅接入，不授予控制权限"}</b>
 <small id="expiry"></small></div>` +
      hint("手机打开 LinkFlow 扫一扫。电脑选择「连接已有设备组」，粘贴下方连接码。") +
      `<div class="codeBox"><code>${esc(lastLink)}</code>${btn("copy-link", "复制", "copy", "secondary")}</div>`,
    btn("revoke", "撤销连接码", "close", "secondary") + btn("close", "完成", "", "primary"),
    "qrDialog",
  );
  const limit = Date.now() + 600000;
  const countdown = () => {
    if (!$("#expiry")) {
      clearInterval(startCountdown);
      return;
    }
    const ttl = Math.ceil((limit - Date.now()) / 1000);
    $("#expiry").textContent =
      ttl > 0
        ? `单次有效 · ${Math.floor(ttl / 60)} 分 ${String(ttl % 60).padStart(2, "0")} 秒后过期`
        : "已过期，请重新生成";
  };
  clearInterval(startCountdown);
  startCountdown = setInterval(countdown, 1000);
  countdown();
}
function accessInfo() {
  const info = classic()
    ? ["连接现有主机", "已使用旧版控制端配对文件。操作会发送至原主机，退出控制台会保留它的运行模式。"]
    : [
        "让下载应用使用汇流",
        "在下载应用的代理设置中选择 SOCKS5 或 HTTP，填写下方本机地址，再在汇流中选中此设备。应用支持多连接下载时，可同时利用多个独立出口。",
      ];
  dialog(
    info[0],
    hint(info[1]) +
      (classic()
        ? ""
        : `<div class="codeBox"><code>${esc(S.Proxy)}</code>${btn("copyproxy", "复制", "copy")}</div>` +
          hint(
            "支持公网 IPv4 的 TCP 80、443、8080、8443 端口。每个连接使用一条出口。关闭加速后，本机代理仍可直连，退出汇流前请取消应用的代理设置。",
          )) +
      (S.Backend === "clash"
        ? hint("已选用 Clash Verge 接入。请保持规则模式，下载应用和匹配的直连规则会临时使用汇流。")
        : ""),
    (!classic() ? btn("backend", "选择接入方式", "", "secondary") : "") + btn("close", "知道了", "", "primary"),
  );
}
function selectTarget(id) {
  const d = devices().find((v) => v.ID === id);
  if (!d || !can() || !d.Ready || !d.Online) {
    warn("目标未就绪，请稍后再试");
    return;
  }
  const summary =
    d.Platform === "OpenWrt"
      ? "若网关已配置，连接到该网桥的终端将使用可用出口。"
      : "这台设备的新连接将按组内可用出口分配。手动接入时，下载应用需先使用本机代理。";
  confirmAction("切换到 " + d.Name + "？", summary, "确认切换", () =>
    action("select", { ID: id }, "已请求切换到 " + d.Name),
  );
}
function selectList() {
  dialog(
    "切换加速设备",
    hint("一次加速一个目标，其他设备可继续提供出口。") +
      devices()
        .map((d) => option("choose", symbol(d), d.Name, deviceStatus(d), d.ID, !d.Online || !d.Ready || !can()))
        .join(""),
  );
}
function switchView() {
  const b = S.Bridge || {};
  dialog(
    "米家联动开关",
    `<div class="identityCard"><span class="platform">${icon("cloud")}</span><div><b>${esc(b.Enabled ? b.State : "尚未启用")}</b><small>${esc(b.Enabled ? b.Topic : "无第三方连接")}</small></div></div>` +
      hint("开关只控制预先指定的一台设备。打开时请求加速，关闭时尝试恢复此前选择。手动切换优先。") +
      hint(
        "此功能使用可选的第三方开关协议，不能恢复小米路由器的原生管理卡片。设备是否能在米家首页显示，取决于第三方接入能力。",
      ) +
      (b.Enabled
        ? hint("目标设备 ID　" + b.Target)
        : hint("默认关闭。只有准备好私有配置并主动使用 -bemfa-file 启动后才会联网。")),
    `<a class="secondary" target="_blank" rel="noopener noreferrer" href="https://github.com/mouseshuo/LinkFlow/blob/main/docs/mijia.md">接入说明 ${icon("external", 15)}</a>` +
      btn("close", "完成", "", "primary"),
  );
}
