"use strict";
function cardRow(title, text, control = "", ico = "") {
  return `<div class="option">${ico ? `<span class="platform">${icon(ico)}</span>` : ""}<div><b>${esc(title)}</b><small>${esc(text)}</small></div>${control}</div>`;
}
function hero(d, detail = false) {
  const isLocal = d?.ID === S.LocalID,
    isHost = d?.ID === S.HostID;
  const name = d?.Name || "等待连接";
  const route = routeState();
  const network = S.Online && S.Mode !== "off";
  const target = detail ? d?.Platform || "设备" : route.active ? "当前加速设备" : route.off ? "当前设备" : route.label;
  let primary;
  if (detail) {
    primary = network && d.ID === S.Target
      ? btn("mode", "恢复原网络", "power", "secondary", "off", can() ? "" : "disabled")
      : btn("choose", "加速此设备", "flash", "primary", d.ID, can() && d.Ready && d.Online ? "" : "disabled");
  } else if (!member() && !classic() && devices().length === 1) {
    primary = btn("group", "设备组", "hub", "primary");
  } else {
    primary = btn("pick", "切换设备", "switch", "primary", "", can() ? "" : "disabled");
  }
  const second = detail
    ? d.Platform === "OpenWrt" && (S.RouterURL || S.Tools?.includes("router"))
      ? routerLink()
      : isLocal
        ? btn("rename", "修改名称", "edit", "textbtn")
        : btn("copyid", "复制设备 ID", "copy", "textbtn", d.ID)
    : network
      ? btn("mode", "恢复原网络", "power", "textbtn", "off", can() ? "" : "disabled")
      : btn("access", classic() ? "系统加速" : "接入指南", "info", "textbtn");
  return `<div class="hero">${artwork(d?.Platform)}<div class="heroText">
 <div class="caption">${icon(detail ? "computer" : "pulse", 16)}${esc(target)}</div>
 <div class="heroName"><h2 title="${esc(name)}">${esc(name)}</h2>${d ? tag(detail ? deviceStatus(d) : isLocal ? "本机" : isHost ? "主机" : d.Platform || "接入端") : ""}</div>
 <div class="buttons">${primary}${second}</div></div></div>`;
}
function modes() {
  const selected = routeState().active ? S.Mode : "";
  const localText = classic() || S.Unified ? "主机双网卡" : S.Extra?.length ? `${S.Extra.length} 个指定出口` : "仅使用主机出口";
  const values = [
    ["pool", "flash", classic() ? "多线路并发" : "按连接分配出口"],
    ["local", "switch", localText],
    ["rules", "rules", classic() || S.Unified ? "按程序名单分配" : "按域名名单分配"],
  ];
  return `<div class="modes">${values
    .map(
      ([
        k,
        i,
        sub,
      ]) => `<button type="button" data-act="mode" data-value="${k}" aria-pressed="${selected === k}" class="mode ${k} ${selected === k ? "selected" : ""}" ${can() ? "" : "disabled"}>
 <span class="modeIcon">${icon(i, 21)}</span><span><b>${modeName(k)}</b><small>${esc(sub)}</small></span>
 ${selected === k ? `<i class="checked">${icon("check", 13)}</i>` : ""}</button>`,
    )
    .join("")}</div>`;
}
// All geometry uses CSS pixels. An SVG without a viewBox keeps type,
// strokes and markers independent of the card's aspect ratio.
const plotResize = window.ResizeObserver ? new ResizeObserver(() => drawPlot()) : null;
if (!plotResize) window.addEventListener("resize", drawPlot);
let observedPlot;
function drawPlot() {
  const el = $("#plot");
  if (!el || !latest) return;
  const width = el.clientWidth, height = el.clientHeight;
  if (width < 130 || height < 80) return;
  const k = unit === "Mbps" ? 1 : 8, now = latest.t, range = period * 1000;
  const sel = samples.filter(v => v.t >= now - range);
  if (!sel.length) return;
  const peak = Math.max(0.04, ...sel.map(v => Math.max(v.rx, v.tx) / k));
  const rows = height < 170 ? 3 : 4;
  const rough = peak * 1.05 / rows;
  const base = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].find(v => v * base >= rough) * base;
  const ticks = Array.from({length: rows + 1}, (_, i) => String(Number((i * step).toFixed(3))));
  const left = Math.max(30, 10 + 7.5 * Math.max(...ticks.map(v => v.length)));
  const w = width - left - 7, top = 12, h = height - top - 28;
  const x = t => left + w * (1 - (now - t) / range);
  const y = v => top + h * (1 - v / k / (step * rows));
  const grid = ticks.map((v,i) => {
    const at = top + h * (1 - i / rows);
    return `<line x1="${left}" x2="${left+w}" y1="${at}" y2="${at}" stroke-dasharray="${i ? "3 4" : "none"}"/>
      <text x="${left-9}" y="${at+4}" text-anchor="end">${v}</text>`;
  }).join("");
  const count = w < 330 ? 2 : 4;
  const times = Array.from({length: count+1}, (_,i) => {
    const sec = period * (count-i) / count;
    const label = !sec ? "现在" : sec%60 ? "−" + sec + " 秒" : "−" + sec/60 + " 分钟";
    return `<text x="${left+w*i/count}" y="${height-5}" text-anchor="${!i ? "start" : i===count ? "end" : "middle"}">${label}</text>`;
  }).join("");
  function series(key,color) {
    const points = sel.map(v => x(v.t).toFixed(1)+","+y(v[key]).toFixed(1)).join(" ");
    return `<defs><linearGradient id="${key}fill" x2="0" y2="1"><stop stop-color="${color}" stop-opacity=".16"/><stop offset="1" stop-color="${color}" stop-opacity=".01"/></linearGradient></defs>
      <polygon fill="url(#${key}fill)" points="${x(sel[0].t)},${top+h} ${points} ${left+w},${top+h}"/>
      <polyline points="${points}" stroke="${color}" stroke-linejoin="round" stroke-linecap="round" stroke-width="2" fill="none"/>
      <circle cx="${left+w}" cy="${y(latest[key])}" r="4" stroke="var(--panel)" stroke-width="1.6" fill="${color}"/>`;
  }
  el._axis = { left, w, x, y, top, h, sel, k, now, range };
  el.querySelector("svg").innerHTML = `<g class="grid">${grid}${times}</g>${series("rx","var(--accent)")}${series("tx","var(--teal)")}`;
  plotHover();
}
function plotHover() {
  const el = $("#plot");
  if (!el?._axis) return;
  const cursor = el.querySelector(".cursor");
  cursor.hidden = true;
  if (hover == null) return;
  const {left,w,x,y,top,h,sel,k,now,range} = el._axis;
  const scale = (hover - el.getBoundingClientRect().left - left) / w;
  if (scale < 0 || scale > 1) return;
  const t = now - (1-scale)*range;
  const point = sel.reduce((a,b) => Math.abs(a.t-t)<Math.abs(b.t-t) ? a : b);
  if (Math.abs(point.t-t)>Math.max(2500,period*16)) return;
  const pos = x(point.t);
  cursor.hidden = false;
  cursor.style.left = pos+"px";
  cursor.style.height = h+"px";
  const tip = cursor.firstElementChild;
  tip.innerHTML = `<time>${new Date(point.t).toLocaleTimeString("zh-CN",{hour12:false})}</time>` +
    [["rx","接收"],["tx","发送"]].map(([name,label]) =>
      `<span><i class="dot ${name}"></i>${label}<b>${fmt(point[name]/k)} ${esc(unit)}</b></span>`).join("");
  const offset = pos+tip.offsetWidth+12 < el.clientWidth ? 12 : -tip.offsetWidth-12;
  tip.style.left = Math.max(-pos,Math.min(el.clientWidth-tip.offsetWidth-pos,offset))+"px";
  for (const key of ["rx","tx"]) cursor.querySelector("."+key+"-mark").style.top = (y(point[key])-top)+"px";
}
function telemetry() {
  const k = unit === "Mbps" ? 1 : 8;
  return `<div class="cardtitle"><h3>${S.Unified || S.ControlOnly ? "主机实时流量" : "实时流量"}</h3><span class="spacer"></span>
 ${btn("period", period / 60 + " 分钟", "", "tiny")}${btn("unit", unit, "", "tiny blue")}</div>
 <div class="numbers">${[
   ["接收", fmt(latest.rx / k), "rx"],
   ["发送", fmt(latest.tx / k), "tx"],
   ["连接数", S.Connections, ""],
 ]
   .map(([n, v, c]) => `<div><small><i class="dot ${c}"></i>${n}</small><strong>${v}</strong></div>`)
   .join("")}</div>
 <div id="plot" aria-label="接收与发送速率曲线"><svg aria-hidden="true"></svg>
 <div class="cursor" hidden><div></div><i class="rx-mark"></i><i class="tx-mark"></i></div></div>
 <div class="cardfoot"><span>本次接收　${size(S.Rx)}</span><span class="spacer"></span>${btn("access", classic() || systemLocal() ? "系统加速" : backendName(S.Backend), "link", "linkbtn")}</div>`;
}
function laneReading(lane, mbps) {
  if (!lane.Available) return lane.RetrySeconds ? lane.RetrySeconds + " 秒后重试" : lane.Status || "未连接";
  const speed = mbps / (unit === "Mbps" ? 1 : 8);
  if (speed > 0) return speed < .005 ? "<0.01" : fmt(speed);
  if (S.Unified && !lane.ID.startsWith("system-")) {
    if (lane.Active) return "等待数据";
    if (lane.Status === "目标无响应") return "目标无响应";
    if (lane.Status === "目标连接失败") return "目标未连通";
    return "等待新连接";
  }
  return fmt(0);
}
function exits() {
  const total = lanes().reduce((n, l) => n + (latest.byLane[l.ID] || 0), 0);
  const list = lanes()
    .map((lane, i) => {
      const dev = devices().find((d) => d.ID === lane.Owner);
      const val = latest.byLane[lane.ID] || 0,
        pct = total ? Math.round((val / total) * 100) : 0;
      const ico = lane.ID === "default" || lane.ID.startsWith("nic-") ? "wifi" : symbol(dev);
      return `<button class="lane" type="button" data-act="lane" data-value="${esc(lane.ID)}" style="--tone:var(--c${i % 5})">
   <span class="platform">${icon(ico, 16)}</span><span class="laneBody"><b><i class="dot ${lane.Available ? "up" : ""}"></i>${esc(lane.Name)}</b>
   <span class="bar"><i style="width:${pct}%"></i></span></span><span class="rate">${esc(laneReading(lane, val))}</span></button>`;
    })
    .join("");
  return `<div class="cardtitle"><h3>网络出口</h3><small>${available().length} / ${lanes().length}</small><div class="spacer"></div><small>${unit}</small></div>
 <div class="lanes">${list || empty("暂无出口", "hub")}</div>
 <div class="cardfoot">调度策略<span class="spacer"></span>${btn("policy", S.Policy || "待连接", "switch", "linkbtn", "", can() ? "" : "disabled")}</div>`;
}
function overview() {
  if (!$("#overview")) {
    body.innerHTML =
      '<div id="overview" class="wrap"><div id="mainHero"></div><div id="modePanel"></div><div class="columns"><section class="card telemetry"></section><section class="card exits"></section></div></div>';
  }
  setHTML($("#mainHero"), hero(chosen()));
  setHTML($("#modePanel"), modes());
  setHTML($(".telemetry"), telemetry());
  setHTML($(".exits"), exits());
  const plot = $("#plot");
  if (plot !== observedPlot) {
    plotResize?.disconnect();
    plotResize?.observe(plot);
    observedPlot = plot;
  }
  drawPlot();
}
function routerLink() {
  if (S.Tools?.includes("router")) return btn("tool", "路由管理", "external", "secondary", "router");
  if (!S.RouterURL) return "";
  return `<a href="${esc(S.RouterURL)}" class="secondary" target="_blank" rel="noopener noreferrer">${icon("external", 16)}路由管理</a>`;
}
const dnsIssues = new Map([
  ["virtual", "仅返回虚拟地址"],
  ["protected", "没有可用的公网地址"],
  ["lookup", "域名解析失败"],
]);
const dnsScope = "个别站点解析受限，不代表出口离线。其他站点仍可使用这条出口。";
function recentDNS(list) {
  const rows = [];
  for (const [issue, reason] of dnsIssues) {
    const names = list.filter((l) => l.DNSIssue === issue).map((l) => `<bdi>${esc(l.Name)}</bdi>`);
    if (names.length) rows.push(`<div>${names.join("、")} · ${reason}</div>`);
  }
  if (!rows.length) return "";
  return `<div class="dnsNote"><b>${icon("info", 14)}近期站点解析</b>${rows.join("")}<small>${dnsScope}</small></div>`;
}
function diagnosticTable(list) {
  return `${recentDNS(list)}<div class="scrollTable"><table><thead><tr><th>出口</th><th>状态</th><th>速率 · ${unit}</th><th>连接</th><th>累计接收</th><th>调度权重</th></tr></thead>
 <tbody>${list
   .map(
     (
       l,
     ) => `<tr><td>${btn("lane", l.Name, "", "linkbtn", l.ID)}</td><td>${badge(l.Status, l.Available ? "" : "neutral")}</td>
 <td>${l.Available ? fmt((latest.byLane[l.ID] || 0) / (unit === "Mbps" ? 1 : 8)) : "—"}</td><td>${l.Active}</td><td>${size(l.Rx)}</td><td>${Number(l.Weight || 0).toFixed(2)}×</td></tr>`,
   )
   .join("")}</tbody></table></div>`;
}
function renderDevice() {
  const d = devices().find((v) => v.ID === focusID);
  const mine = d.ID === S.LocalID,
    root = d.ID === S.HostID;
  const own = lanes().filter((l) => l.Owner === d.ID);
  const tabs = [
    ["detail", "设备信息"],
    ["traffic", "线路状态"],
    ["tools", "更多操作"],
  ];
  const items = [
    ["系统", d.Platform || "未知"],
    ["角色", root ? "主机" : mine ? "本机" : (classic() || d.SystemDevice) && !d.Ready && d.Share ? "仅提供出口" : "接入端"],
    ["当前状态", deviceStatus(d)],
    ["提供出口", d.Share ? "是" : "否"],
    ["往返时间", d.Online && !root && !classic() && !d.SystemDevice ? (d.RTT || "< 1") + " ms" : "—"],
    ["已有出口", own.length + " 条"],
  ];
  let data = `<div class="facts">${items.map(([k, v]) => `<div><span>${k}</span><b>${esc(v)}</b></div>`).join("")}</div>`;
  if (activeTab === "traffic") data = own.length ? diagnosticTable(own) : empty("此设备目前没有提供出口", "hub");
  if (activeTab === "tools")
    data =
      cardRow("设备标识", d.ID, btn("copyid", "复制", "copy", "secondary", d.ID)) +
      (mine ? cardRow("接入方式", backendName(S.Backend), btn("access", "设置", "settings")) : "") +
      (!mine && !root && !member() && !classic() && !d.SystemDevice
        ? cardRow(
            "撤销配对",
            "移除后需用新的二维码重新配对。",
            btn("forget", "移除设备", "trash", "danger", d.ID),
          )
        : "") +
      (d.Platform === "OpenWrt"
        ? cardRow("路由管理", "仅本机保存管理地址。", routerLink() || btn("router", "添加地址", "plus"))
        : "");
  return `${hero(d, true)}<div class="tabs">${tabs.map(([k, t]) => btn("tab", t, "", activeTab === k ? "active" : "", k)).join("")}</div><section class="card flat">${data}</section>`;
}
function settings() {
  const home = !classic() && !member() && !S.Unified;
  const mode = backendName(S.Backend);
  const port = S.Proxy ? S.Proxy + " · HTTP / SOCKS5" : "服务未启动";
  const themeText = { auto: "跟随系统", light: "浅色", dark: "深色" }[theme];
  const right = `<div class="buttons">${routerLink()}${btn("router", S.RouterURL ? "更改" : "添加地址", S.RouterURL ? "edit" : "plus")}</div>`;
  let connection = classic() || systemLocal()
    ? cardRow("系统加速", "由配对主机管理系统线路。", btn("access", "使用说明", "info"), "hub")
    : cardRow(
        mode,
        port,
        `<div class="buttons">${btn("copyproxy", "复制", "copy")}${btn("access", "接入指南", "arrow")}</div>`,
        "link",
      ) +
      cardRow(
        "接入方式",
        S.Enabled ? "请先恢复原网络再更改。" : "选择此机作为加速对象时生效。",
        btn("backend", "选择方式", "settings", "secondary", "", S.Enabled ? "disabled" : ""),
        "switch",
      );
  if (home)
    connection +=
      cardRow(
        "主机出口",
        S.Extra?.length ? `已选择 ${S.Extra.length} 张网卡` : "使用系统默认出口。",
        btn("interfaces", "选择网卡", "wifi"),
        "hub",
      ) +
      cardRow(
        "设备配对",
        S.Listen ? "配对入口已开启，监听私有网卡。" : "仅本机可访问，创建邀请后开放配对。",
        `<div class="buttons">${S.Listen && devices().length === 1 ? btn("closehub", "关闭监听") : ""}${btn("pair", "添加设备", "plus")}</div>`,
        "computer",
      );
  if (member() && !systemLocal())
    connection +=
      cardRow(
        "共享本机出口",
        "允许组内选中的设备使用本机带宽。",
        btn("share", S.Share ? "已开启" : "已关闭", "", "toggle " + (S.Share ? "on" : "")),
        "hub",
      ) +
      cardRow("退出设备组", "会通知主机移除此设备。离线退组后，可在主机手动移除。", btn("leave", "退出设备组", "", "danger"), "power");
  const b = S.Bridge || {};
  return `<section class="card options"><h3>设备组</h3>
 ${S.Unified ? cardRow("我的设备", devices().length + " 台设备 · " + available().length + " 条可用出口", btn("group", S.LocalHost ? "添加设备" : "管理设备组", "hub"), "hub") : cardRow(S.SystemView ? "系统加速" : member() ? "已加入设备组" : "主机与配对", S.SystemView ? "查看和管理已配对的系统线路。" : "在主机生成二维码，其他设备扫码或粘贴连接码加入。", btn("group", "管理设备组", "hub"), "hub")}</section>
 <section class="card options"><h3>本机与连接</h3>
 ${cardRow(S.Name, role(), btn("rename", "重命名", "edit"), "computer")}${connection}</section>
 <section class="card options"><h3>路由与联动</h3>
 ${cardRow("路由管理", S.RouterURL ? "管理入口只保存在这台设备上。" : "保存路由器的局域网管理地址。", right, "router")}
 ${cardRow("米家开关 · 可选", b.Enabled ? b.State + " · " + (b.Active ? "已开启加速" : "未接管") + (b.Last ? " · " + b.Last : "") : "未启用，未连接第三方服务。", btn("switch-info", "查看详情", "arrow"), "cloud")}
 </section><section class="card options"><h3>外观与应用</h3>
 ${cardRow("外观模式", themeText, btn("themes", "选择主题", "moon"), "sun")}
 ${cardRow("软件更新", "当前版本 " + S.Version, btn("update-check", "检查更新", "sync"), "sync")}
 ${cardRow("关于汇流", "LinkFlow " + S.Version + " · MIT", btn("about", "关于", "info"), "info")}
 ${cardRow("退出汇流", classic() ? "停止本机控制台，保留远端主机当前状态。" : "停止本机服务，释放临时接入。", btn("quit", "退出", "power", "danger"), "power")}</section>`;
}
function renderEvents() {
  if (!$("#events")) {
    body.innerHTML = `<div class="wrap" id="events"><section class="card"><div class="tools"><input id="event-filter" type="search" placeholder="搜索运行记录" aria-label="搜索运行记录" maxlength="60"><select id="filter-kind" aria-label="事件类型"></select><span class="spacer"></span>${btn("export", "导出 CSV", "down")}</div><div id="event-rows"></div></section></div>`;
    $("#event-filter").value = eventText;
  }
  const list = S.Events || [],
    kinds = [...new Set(list.map((e) => e.Kind))].filter(Boolean);
  if (!kinds.includes(eventKind)) eventKind = "";
  setHTML(
    $("#filter-kind"),
    ["", ...kinds].map((v) => `<option value="${esc(v)}">${esc(v || "全部类型")}</option>`).join(""),
  );
  $("#filter-kind").value = eventKind;
  const rows = list.filter(
    (e) =>
      (!eventKind || e.Kind === eventKind) && e.Message.toLowerCase().includes(eventText.trim().toLowerCase()),
  );
  const results = rows
    .map(
      (e) =>
        `<div class="event"><time>${new Date(e.At).toLocaleString("zh-CN", { hour12: false })}</time>${tag(e.Kind || "事件", e.Kind === "异常" ? "warn" : "")}<span>${esc(e.Message)}</span></div>`,
    )
    .join("");
  setHTML(
    $("#event-rows"),
    `<p class="hint">共 ${rows.length} 条记录。导出包含当前会话的全部可见记录。</p>` +
      (results || empty("没有匹配的运行记录", "history")),
  );
}
function renderPage() {
  if (page === "downloads" && (!classic() || S.SystemView)) {
    renderDownloads();
    return;
  }
  if (page === "overview") {
    overview();
    return;
  }
  if (page === "events") {
    renderEvents();
    return;
  }
  const doms = S.Domains || [];
  let html = "";
  if (page === "diagnose") {
    html = `<section class="card options"><h3>连接概况</h3>
  ${cardRow(`${devices().filter((d) => d.Online).length} / ${devices().length} 台设备在线`, S.Issue || S.Note || "检测已配对设备的响应，清除线路重试等待。", btn("check", "检测线路", "pulse", "secondary", "", can() ? "" : "disabled"), "pulse")}
  ${cardRow("调度方式", S.Adaptive ? "根据近期传输速度和活跃连接分配新连接。" : "在可用线路之间轮流分配。", btn("policy", S.Policy || "选择", "switch", "secondary", "", can() ? "" : "disabled"), "hub")}
  </section><section class="card"><div class="cardtitle"><h3>出口状态</h3><div class="spacer"></div>${btn("unit", unit, "", "tiny blue")}</div>${diagnosticTable(lanes())}
  <p class="hint">可用表示已具备分配条件。实际速度受目标服务器、接入方式和各条线路的共享带宽影响。</p></section>`;
  }
  if (page === "rules") {
    const old = classic() || S.Unified;
    html = `<section class="card options"><h3>${modeName("rules")}</h3>
  ${cardRow(old ? "沿用主机的下载程序名单" : "使用域名及其子域名匹配", old ? S.SystemView || systemLocal() ? "下载程序使用指定线路，其余程序沿用主机规则。" : "请在主机上编辑名单。" : "主机代理将匹配的连接分给可用出口，其他连接走默认网络。", btn("mode", S.Mode === "rules" ? "恢复原网络" : "启用分流", "rules", "primary", S.Mode === "rules" ? "off" : "rules", can() ? "" : "disabled"), "rules")}</section>`;
    if (S.SystemView || systemLocal()) {
      html += `<section class="card"><div class="cardtitle"><h3>自定义下载程序</h3><span class="spacer"></span>${btn("apps","编辑名单","edit")}</div>
        <div class="domain-list">${(S.Extra || []).map((v) => `<code>${esc(v)}</code>`).join("") || empty("只使用主机内置名单", "rules")}</div></section>`;
    }
    if (!old)
      html += `<section class="card"><div class="cardtitle"><h3>域名名单</h3><small>${doms.length} / 256</small><div class="spacer"></div>${btn("domains", "编辑名单", "edit", "secondary", "", can() ? "" : "disabled")}</div>
  <div class="domain-list">${doms.map((v) => `<code>${esc(v)}</code>`).join("") || empty(S.Manage ? "暂未添加域名" : "需要主机管理权限")}</div>
  <p class="hint">应用需要把域名交给代理。只收到 IP 地址时，无法按域名匹配。</p></section>`;
  }
  if (page === "settings") html = settings();
  if (page === "device") html = renderDevice();
  if (!$("#other")) body.innerHTML = '<div id="other" class="wrap"></div>';
  setHTML($("#other"), html);
}
