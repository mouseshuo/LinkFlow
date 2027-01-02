"use strict";
let confirmHandler = null,
  lastLink = "",
  clipboardSlot = "",
  dialogType = "",
  startCountdown = 0;
function dialog(title, content, buttons = "", kind = "") {
  document.body.classList.remove("typing");
  dialogType = kind;
  dialogSeq++;
  confirmHandler = null;
  const opener = modal.open ? null : document.activeElement;
  if (opener && opener !== document.body) modal._opener = opener;
  modal.className = kind;
  modal.innerHTML = `<div class="dialog-title"><h2 id="modal-title">${esc(title)}</h2><button class="iconbtn" data-act="close" aria-label="关闭">${icon("close")}</button><div id="dialog-status" role="status" hidden></div></div><div class="dialog-body">${content}<div id="form-error" role="alert"></div></div>${buttons ? `<div class="dialog-foot">${buttons}</div>` : ""}`;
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
  `<label class="field">${esc(label)}<input type="${type}" id="${id}" placeholder="${esc(placeholder)}" value="${esc(value)}" maxlength="${max}" autocomplete="off" spellcheck="false" ${other}></label>`;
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
    if (/virtual|docker|vmnet|vethernet|wsl|tun|hyper|loopback/i.test(x.Name)) return 4;
    if (/^100\./.test(x.Address)) return 2;
    if (/^(?:wlan|wi-?fi|en0|eth0|br-lan|无线|以太网$)/i.test(x.Name)) return 0;
    return 1;
  };
  return [...(S.Interfaces || [])].filter((x) => x.Private).sort((a, b) => rank(a) - rank(b));
}
function addressPicker() {
  const addresses = suitableAddresses();
  const primary = S.Listen || S.SavedListen;
  if (primary) {
    const port = primary.split(":")[1];
    const choices = (window.LinkFlowAndroid ? [] : addresses).filter(x => !/^100\./.test(x.Address) && !/virtual|docker|vmnet|vethernet|wsl|tun|hyper|loopback/i.test(x.Name))
      .map(x => ({ addr: x.Address + ":" + port, label: "同一局域网 · " + x.Name }))
      .filter(x => x.addr !== primary && (!S.LANListen || S.LANListen === x.addr));
    const main = { addr: primary, label: addresses.find(x => x.Address === primary.split(":")[0])?.Name || "原主机地址" };
    if (/^100\./.test(primary)) choices.push(main);
    else choices.unshift(main);
    return '<label class="field">扫码连接方式<select id="bindAddress">' +
      choices.map(x => '<option value="' + esc(x.addr) + '">' + esc(x.label + " · " + x.addr) + '</option>').join("") +
      '</select></label>' + hint("普通码用于同一路由器下的设备，或已加入同一虚拟专网的设备。");
  }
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
function mobileOption() {
  return S.MobileSupported && !S.MobilePaused ?
    option("mobile-invite", "globe", "Wi-Fi / 5G 跨网码", "手机只需 LinkFlow，换网后自动重连。") : "";
}
// The invitation stays in memory only, until it is revoked, replaced or expires.
let invite = null;
function forgetInvite() {
  invite = null;
  lastLink = "";
}
const inviteLive = () => !!invite && S?.InvitationActive !== false && Date.now() < invite.until && mono() < invite.limit;
const inviteOption = () =>
  inviteLive() ? option("show-invite", "grid", "查看当前连接码", "还没有过期，可继续给新设备扫码。") : "";
function welcome() {
  if (S.Unified) {
    if (!S.LocalHost) return dialog("我的设备组",
      hint("主机 " + (host()?.Name || "名称未知") + " · " + devices().length + " 台设备。请在主机上生成二维码添加新成员。") +
      (can() ? option("pick", "computer", "切换加速设备", "选择使用组内线路的设备。") : "") +
      (!canShareHere() ? "" : option("share", "hub", "共享本机出口", S.Share ? "已开启，点按后立即停止。" : "已关闭，点按可允许其他设备使用本机网络。")) +
      option("leave", "power", "退出设备组", "清除本机配对，退出后需要重新扫码。"));
    const pause = S.MobilePaused ? option("mobile-on", "globe", "恢复跨网连接", "恢复已配对设备的连接。") :
      S.MobileOpen || S.MobilePaired ? option("mobile-off", "globe", "暂停跨网连接", "保留配对记录。") : "";
    return dialog("添加设备", inviteOption() + mobileOption() +
      option("invite", "grid", "同一 Wi-Fi 或专网", "生成一次性配对码。") +
      '<details><summary>管理设备和连接</summary>' + pairedRows() + pause +
      option("rebind-host", "link", "更换主机地址", S.Listen || S.SavedListen || "选择本机地址") + '</details>');
  }
  const paired = S.Listen || S.SavedListen;
  const back = S.HasSystem ? option("switch-view", "switch",
    S.SystemView ? "扫码组网" : "返回系统加速",
    S.SystemView ? "作为主机生成二维码，或加入已有设备组。现有线路保持运行。" : "查看已接入的设备、系统流量和应用分流。") : "";
  if (S.SystemView) {
    dialog("我的设备组",
      hint("当前由 " + (host()?.Name || "已配对主机") + " 调度。切换视图不会改变加速对象。") +
      (can() ? option("pick", "computer", "切换加速设备", "选择哪台设备使用当前线路。") : "") + mobileOption() + back);
    return;
  }
  if (member()) {
    dialog("我的设备组", hint("已配对 " + (host()?.Name || "主机") + "。下次打开会自动重连。请在主机上添加其他设备。") +
      back + option("leave", "power", "退出设备组", "清除本机配对并通知主机。"));
    return;
  }
  const add = option("invite", "grid", paired ? "添加设备" : "作为主机",
    classic() ? "生成一次性二维码，仅允许查看或控制已接入的设备。" : "生成一次性二维码，邀请其他设备连接这台主机。");
  let more = "";
  if (paired) {
    if (S.MobileSupported && (S.MobilePaired || S.MobileOpen || S.MobilePaused))
      more += S.MobilePaused ? option("mobile-on", "globe", "恢复跨网连接", "已暂停，配对记录已保留。") :
        option("mobile-off", "globe", "关闭跨网入口", S.MobileOpen ? "允许已配对设备通过 Wi-Fi 和 5G 重连。" : "等待主机的跨网服务恢复。");
    more += option("rebind-host", "link", "更换主机地址", paired);
    if (classic() ? !S.Linked?.length : devices().length <= 1)
      more += option("closehub", "power", "关闭监听", "停用当前连接码，停止接收配对。");
  } else if (!classic() && devices().length <= 1 && !S.Bridge?.Enabled) {
    more = option("join", "link", "加入设备组", "用安卓设备扫一扫，或粘贴主机生成的连接码。");
  }
  dialog("设备组", inviteOption() + mobileOption() + add + more + pairedRows() + back);
}
let joinAttempt = 0;
async function joinGroup(attempt = ++joinAttempt, retry = 0) {
  const input = $("#invite-code"), code = input.value.trim(), share = checked("share-on-join");
  const status = $("#join-status");
  const current = () => attempt === joinAttempt && modal.open && $("#invite-code") === input &&
    input.value.trim() === code && checked("share-on-join") === share;
  $("#form-error").textContent = "";
  status.textContent = retry ? "正在重试跨网连接（" + retry + "/5）…" : "正在连接主机…";
  const r = await action("join", { Invite: code, Share: share }, "已连接，正在同步设备", false, e => {
    status.textContent = "";
    if (!current()) return true;
    if (!e.retryMobile || !code.startsWith("lfc2.") || retry >= 5) return false;
    status.textContent = "跨网入口还未连通，5 秒后自动重试。请保持主机入口开启，无需重新扫码。";
    const again = () => {
      if (!current()) {
        if (attempt === joinAttempt) status.textContent = "";
      } else if (document.hidden || busy) setTimeout(again, 1000);
      else joinGroup(attempt, retry + 1);
    };
    setTimeout(again, 5000);
    return true;
  });
  if (r) navigate("overview");
}
function joinForm() {
  dialog(
    "连接已有设备组",
    hint("使用 5G 或不同 Wi-Fi 时，请扫主机生成的「Wi-Fi / 5G 跨网码」。同一局域网可用普通码。") +
      `<label class="field">连接码<textarea id="invite-code" maxlength="4096" spellcheck="false" placeholder="粘贴一次性连接码" autofocus></textarea></label>
 <div class="subactions">${scanButton()}${btn("paste-code", "粘贴连接码", "copy", "linkbtn")}</div>` +
      checkBox("share-on-join", "共享本机出口", "让组内选中的设备使用本机网络，会消耗手机流量。仅加速本机时无需勾选。") +
      '<div id="join-status" class="hint" role="status"></div>',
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
    (S.Unified ? "" : mobileOption()) +
    hint("为自己的设备生成一次性连接码，10 分钟内有效。请勿转发给其他组。") +
      checkBox("manage-invite", "允许切换加速对象", "受信任的设备可以选择组内目标、调整模式和调度。", true) +
      addressPicker(),
    foot("do-invite", "生成二维码", "grid"),
  );
}
async function newLink(address = S.Listen, manage = true, mobile = false) {
  if (busy) return notice("上一项操作还在处理，请稍候", true);
  const go = $(".dialog-foot .primary");
  if (go) {
    go.disabled = true;
    go.textContent = "正在生成…";
  }
  if (mobile) notice("正在启动跨网入口，可能需要一些时间");
  const origin = dialogSeq,
    host = S.HostID;
  // Counting from the request can only end early, never after the real expiry.
  const until = Date.now() + 600000,
    limit = mono() + 600000;
  const r = await action("invite", { Address: address, Manage: manage, LocalNetwork: !mobile, Mobile: mobile, Allow: mobile }, "", true);
  if (!r) {
    if (go?.isConnected) {
      go.disabled = false;
      go.textContent = "重新生成";
    }
    return;
  }
  if (host !== S.HostID) return;
  invite = { link: r.Value, qr: r.QR, address, manage, mobile, until, limit, host, expiry: S.InvitationUntilMS };
  lastLink = r.Value;
  if (modal.open && dialogSeq === origin) showInvite();
  else notice("连接码已生成，可在添加设备中查看");
}
function showInvite() {
  if (!invite) return welcome();
  const { link, qr, address, manage, mobile } = invite;
  lastLink = link;
  dialog(
    "连接新设备",
    `<div class="qr">
 ${qr ? `<div class="qrBox"><img src="${esc(qr)}" alt="LinkFlow 一次性连接码" width="240" height="240"></div>` : ""}
 <b>${manage ? "连接自己的设备，允许切换加速对象" : "仅接入，不授予控制权限"}</b>
 <small id="expiry"></small></div>` +
      hint(mobile ? "用手机 LinkFlow 扫码。首次开启后，公网域名可能需要几分钟生效。请保持入口开启，重试时可沿用此码。生成其他码会使此码失效。" : (/^100\./.test(address) ? "请先接入主机所在的专网，再打开 LinkFlow 扫码。" : "请先连接同一路由器的 Wi-Fi，再打开 LinkFlow 扫码。") + " 主机 " + address) +
      `<div class="codeBox"><code>${esc(link)}</code>${btn("copy-link", "复制", "copy", "secondary")}</div>` +
      hint(`关闭后仍可从添加设备中找回。请在新设备上查看是否连接成功，当前组内有 ${devices().length} 台设备。`),
    btn("revoke", "撤销连接码", "close", "secondary") + btn("close", "完成", "", "primary"),
    "qrDialog",
  );
  const countdown = () => {
    const el = $("#expiry");
    if (!el) {
      clearInterval(startCountdown);
      return;
    }
    if (inviteLive()) {
      const ttl = Math.ceil(Math.min(invite.until - Date.now(), invite.limit - mono()) / 1000);
      el.textContent = `单次有效 · 约 ${Math.floor(ttl / 60)} 分 ${String(ttl % 60).padStart(2, "0")} 秒后过期`;
      return;
    }
    clearInterval(startCountdown);
    forgetInvite();
    modal.querySelector(".dialog-body").innerHTML =
      `<div class="qr"><div class="qrBox expired">${icon("time", 30)}<b>连接码已过期</b></div></div>` + hint("过期的连接码不能再使用。需要时请重新生成。") + '<div id="form-error" role="alert"></div>';
    modal.querySelector(".dialog-foot").innerHTML = btn("close", "关闭") + btn(mobile ? "mobile-invite" : "invite", "重新生成", "grid", "primary");
  };
  clearInterval(startCountdown);
  startCountdown = setInterval(countdown, 1000);
  countdown();
}
function accessInfo() {
  const info = classic() || systemLocal()
    ? ["连接现有主机", "由已配对主机负责网络调度。关闭窗口不影响主机当前的加速状态。"]
    : [
        "让下载应用使用汇流",
        "在下载应用的代理设置中选择 SOCKS5 或 HTTP，填写下方本机地址，再在汇流中选中此设备。应用支持多连接下载时，可同时利用多个独立出口。",
      ];
  dialog(
    info[0],
    hint(info[1]) +
      (classic() || systemLocal()
        ? ""
        : `<div class="codeBox"><code>${esc(S.Proxy)}</code>${btn("copyproxy", "复制", "copy")}</div>` +
          hint(
            "支持公网 IPv4 的 TCP 80、443、8080、8443 端口。每个连接使用一条出口。关闭加速后，本机代理仍可直连，退出汇流前请取消应用的代理设置。",
          )) +
      (S.Backend === "clash"
        ? hint("已选用 Clash Verge 接入。请保持规则模式，下载应用和匹配的直连规则会临时使用汇流。")
        : ""),
    (!classic() && !systemLocal() ? btn("backend", "选择接入方式", "", "secondary", "", canChangeBackend() ? "" : "disabled") : "") + btn("close", "知道了", "", "primary"),
  );
}
const downloadRisk = () => (S.Download?.Running ? "本机正在下载，接收端变化可能中断这个任务。" : "");
function selectTarget(id) {
  const d = named(id);
  if (!d || !can() || !d.Ready || !d.Online) {
    warn("目标暂时不可接收，请稍后再试");
    return;
  }
  const same = d.ID === S.Target && routeState().active && S.Mode === "pool";
  if (same && !autoOn()) return notice(d.Name + " 已是当前接收端");
  const summary =
    (S.SystemView || d.SystemDevice) && d.Platform!=="OpenWrt" ? "主机确认接入后，新的下载连接将使用可用出口。" : d.Platform === "OpenWrt"
      ? "若网关已配置，连接到该路由器且符合条件的终端会一同受益。"
      : "这台设备的新连接将按组内可用出口分配。手动接入时，下载应用需先使用本机代理。";
  confirmAction(
    (S.Mode === "off" ? "选择 " + d.Name + " 并开始加速？" : same ? "固定由 " + d.Name + " 接收？" : "切换到 " + d.Name + "？"),
    [autoOn() ? "会退出空闲互助，改为指定这台设备。" : "", summary, same ? "" : "已有连接不会迁移，可能会中断。", same ? "" : downloadRisk()].filter(Boolean).join(""),
    S.Mode === "off" ? "选择并加速" : "确认切换",
    () => {
      if (!can()) return warn("主机正在忙，请稍后再试");
      return submit("select", { ID: id }, {
        label: "指定 " + d.Name + " 接收",
        success: "已由 " + d.Name + " 接收加速",
        done() {
          if (!routeConfirmed("pool", id)) return false;
          if (!routeState().active) this.success = "已指定 " + d.Name + "，暂无可用出口";
          return true;
        },
      });
    },
  );
}
function selectList() {
  const keep = canLeaveAuto()
    ? option("assist-off", "target", routeState().active ? "保留当前接收端 · " + named(S.Target).Name : "关闭空闲互助", routeState().active ? "关闭自动选择，继续加速这台设备。" : "不再自动选择接收端。")
    : "";
  dialog(
    S.Mode === "off" ? "选择加速设备" : autoOn() ? "改为指定设备" : "切换加速设备",
    hint("一次加速一个目标，其他设备可继续提供出口。") +
      keep +
      orderedDevices()
        .map((d) => option("choose", symbol(d), d.Name, deviceStatus(d) + (d.Online && !d.Ready ? " · 暂不可选" : ""), d.ID, !d.Online || !d.Ready || !can()))
        .join(""),
  );
}
function startAssist() {
  const a = assist();
  if (a?.mode === "auto") {
    if (!canLeaveAuto()) return notice(assistPhase(a).note);
    return confirmAction("关闭空闲互助？", "停止自动选择接收端，正在切换的请求仍会继续。", "关闭互助", stopAssist);
  }
  if (!canAssist()) return notice(assistPhase(a).note, true);
  const go = () => {
    if (!canAssist()) return warn(assistPhase().note);
    return submit("assist", { Mode: "auto" }, {
      label: "开启空闲互助",
      success: "空闲互助已开启",
      done: () => assist()?.mode === "auto",
    });
  };
  if (S.Mode !== "pool") return confirmAction("开启空闲互助？", "将切换到多路加速，自动选择接收端。" + downloadRisk(), "切换并开启", go);
  if (!S.Download?.Running) return go();
  confirmAction("开启空闲互助？", downloadRisk() + "只有空闲且已共享的成员会协助，忙碌的设备保留自己的网络。", "开启互助", go);
}
function stopAssist() {
  if (!canLeaveAuto()) return warn("主机正在忙，请稍后再试");
  return submit("assist", { Mode: "manual" }, {
    label: "关闭空闲互助",
    success: "已回到指定设备",
    done: () => assist()?.mode === "manual",
  });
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
        ? hint("目标设备 ID　" + (b.Target || "未指定"))
        : hint("默认关闭。只有准备好私有配置并主动使用 -bemfa-file 启动后才会联网。")),
    `<a class="secondary" target="_blank" rel="noopener noreferrer" href="https://github.com/mouseshuo/LinkFlow/blob/main/docs/mijia.md">接入说明 ${icon("external", 15)}</a>` +
      btn("close", "完成", "", "primary"),
  );
}
