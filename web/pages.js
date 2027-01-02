"use strict";
function cardRow(title, text, control = "", ico = "") {
  return `<div class="option">${ico ? `<span class="platform">${icon(ico)}</span>` : ""}<div><b>${esc(title)}</b><small>${esc(text)}</small></div>${control}</div>`;
}
const toggle = (on, label, extra = "") =>
  `<button type="button" class="switch ${on ? "on" : ""}" role="switch" aria-checked="${!!on}" aria-label="${esc(label)}" data-act="share" ${extra}><i></i></button>`;
const segment = (op, items, now, label) =>
  `<div class="segment" role="group" aria-label="${esc(label)}">${items.map(([k, t]) => `<button type="button" data-act="${op}" data-value="${k}" aria-pressed="${k === now}">${esc(t)}</button>`).join("")}</div>`;
const pageTabs = () =>
  `<div class="segment pageTabs" role="group" aria-label="诊断内容">${[["diagnose", "线路"], ["events", "运行记录"]].map(([k, t]) => `<button type="button" data-page="${k}" aria-pressed="${page === k}">${t}</button>`).join("")}</div>`;
const pageHead = (title, back = "", extra = "") =>
  `<div class="pageHead">${back ? `<button type="button" class="iconbtn" data-page="${back}" aria-label="返回${pages[back][1]}">${icon("back", 20)}</button>` : ""}<h2>${esc(title)}</h2><span class="spacer"></span>${extra}</div>`;
function routerNote(d) {
  if (d?.Platform !== "OpenWrt") return "";
  if (!autoOn() || devices().filter((v) => v.Platform === "OpenWrt").length !== 1)
    return "路由器下符合条件的 Wi-Fi 或有线终端可通过它加速";
  const n = assist()?.clients;
  if (n == null) return "路由器下符合条件的终端可通过它加速，终端数未知";
  return n ? `${n} 台终端有符合条件的流量，新连接可通过路由器加速` : "路由器下暂无符合条件的活跃终端";
}
function helperNote() {
  if (!autoOn()) return `${available().length} 条可用出口，新连接自动分配`;
  const n = assist().helpers.filter((id) => id !== S.Target && named(id)).length;
  return n ? `${n} 台空闲设备可协助，新连接按需分配` : "暂时没有空闲设备协助";
}
function shareText() {
  const own = lanes().filter((l) => l.Owner === S.LocalID);
  if (busyOp === "share") return "正在更改…";
  if (!S.Share) return "已关闭，保留配对";
  if (linkState() !== "ok") return "已开启。状态暂时无法刷新";
  if (!S.Online) return "已开启。主机离线，目前无人使用";
  if (own.some((l) => laneRate(l.ID) > 0)) return "已开启，本机出口有传输";
  return "已开启，组内设备可使用本机网络";
}
function shareStrip() {
  return `<span class="platform">${icon("share")}</span><div><b>共享本机出口</b><small>${esc(shareText())}</small></div>${toggle(S.Share, "共享本机出口", busyOp === "share" ? "disabled" : "")}`;
}
// The headline names a receiver only after the host reports it in effect.
function hero(d = null) {
  const route = routeState(),
    auto = autoOn(),
    running = S.Online && (S.Mode !== "off" || auto);
  const before = lastKnown ? "上次确认的接收端：" + lastKnown.name : "";
  let caption = route.label,
    title,
    sub = route.note || "",
    shown = route.active ? named(S.Target) : null;
  if (d) {
    shown = d;
    caption = d.Platform || "设备";
    title = d.Name;
    sub = d.ID === S.Target && route.active ? routerNote(d) : "";
  } else if (route.active) {
    caption = S.Mode === "pool" ? "正在接收加速" : "主机正在使用" + modeName();
    title = shown.Name;
    sub = S.Mode === "pool" ? [routerNote(shown), helperNote()].filter(Boolean).join("。") : "按主机的设置分配线路";
  } else if (linkState() === "ok" && S.Online && switching()) {
    caption = "正在调整";
    title = pendingTarget() ? "等待 " + (named(pendingTarget())?.Name || "目标设备") + " 确认" : "等待主机确认";
    sub = before;
  } else if (route.off) {
    caption = auto ? "空闲互助" : "原网络";
    title = auto ? assistPhase().label : "未启用加速";
    sub = auto ? assistPhase().note : S.Note || "选择一台设备即可开始";
  } else {
    title = route.label;
    sub = [route.note, before].filter(Boolean).join(" ");
    caption = S.Online && linkState() === "ok" && named(S.Target) ? "目标 " + named(S.Target).Name : "当前状态";
  }
  const ready = can();
  let buttons = "";
  if (d) {
    const mine = d.ID === S.Target && S.Online && S.Mode !== "off";
    if (S.Manage)
      buttons = mine
        ? btn("mode", "恢复原网络", "power", "secondary", "off", ready ? "" : "disabled")
        : btn("choose", S.Mode === "off" ? "选择并加速" : "加速此设备", "flash", "primary", d.ID, ready && d.Ready && d.Online ? "" : "disabled");
    buttons +=
      d.Platform === "OpenWrt" && (S.RouterURL || S.Tools?.includes("router"))
        ? routerLink()
        : d.ID === S.LocalID
          ? btn("rename", "修改名称", "edit", "textbtn")
          : btn("copyid", "复制设备 ID", "copy", "textbtn", d.ID);
  } else {
    if (!member() && !classic() && devices().length === 1) buttons = btn("group", "添加设备", "plus", "primary");
    if (S.Manage) {
      buttons += btn("pick", S.Mode === "off" ? "选择并加速" : "切换设备", S.Mode === "off" ? "flash" : "switch", buttons ? "secondary" : "primary", "", ready ? "" : "disabled");
      if (running) buttons += btn("mode", "恢复原网络", "power", "secondary", "off", ready ? "" : "disabled");
    }
    if (!running) buttons += btn("access", classic() ? "系统加速" : "接入指南", "info", "textbtn");
  }
  const mark = d ? tag(deviceStatus(d)) : shown ? tag(shown.ID === S.LocalID ? "本机" : shown.ID === S.HostID ? "主机" : shown.Platform || "接入端") : "";
  return `${artwork(shown?.Platform || (named(S.Target) || local())?.Platform)}<div class="heroText">
 <div class="caption"><i class="dot ${route.active && (!d || d.ID === S.Target) ? "up" : ""}"></i>${esc(caption)}</div>
 <div class="heroName"><h2 title="${esc(title)}">${esc(title)}</h2>${mark}</div>${sub ? `<p>${esc(sub)}</p>` : ""}</div>
 <div class="buttons">${buttons}</div>`;
}
// Home offers two strategies. Everything else that shapes routing is in settings.
function strategy() {
  const a = assist(),
    auto = a?.mode === "auto",
    phase = assistPhase(a),
    pool = S.Mode === "pool" || auto;
  const target = named(S.Target);
  const manualNote = auto
    ? "选一台设备固定接收，其他已共享的可用出口协助"
    : routeState().active && pool && target
      ? "固定加速 " + target.Name + "，全部已共享的可用出口协助"
      : "选一台设备固定接收，全部已共享的可用出口协助";
  const card = (op, ico, name, note, on, enabled, extra = "") =>
    `<button type="button" class="plan ${on ? "selected" : ""}" data-act="${op}" aria-pressed="${on}" title="${esc(note)}" ${enabled ? "" : "disabled"}><span class="modeIcon">${icon(ico, 20)}</span><span class="planText"><b>${name}${extra}</b><small>${esc(note)}</small></span>${on ? `<i class="checked">${icon("check", 13)}</i>` : ""}</button>`;
  const idle = linkState() === "ok" && S.Online;
  if (!S.Manage)
    return `<div class="planNote">${icon(auto ? "assist" : "target", 17)}<span><b>${!idle ? "策略暂时未知" : auto ? "空闲互助" : S.Mode === "pool" ? "指定设备" : modeName()}</b>　由主机选择接收设备。你仍可管理本机的共享和下载。</span>${auto && idle ? badge(phase.label, phase.kind) : ""}</div>${auto && idle ? assistDetail(a) : ""}`;
  const other = idle && !auto && !["pool", "off"].includes(S.Mode);
  return `<div class="plans">${card("manual", "target", "指定设备", manualNote, idle && !auto && S.Mode === "pool", can() || canLeaveAuto())}
 ${card("assist-on", "assist", "空闲互助", idle ? phase.note : "等待主机恢复连接后再选择。", idle && auto, canLeaveAuto() || canAssist(), auto || !a?.available ? badge(idle ? phase.label : "等待主机", idle ? phase.kind : "neutral") : "")}</div>${auto && idle ? assistDetail(a) : ""}${other ? `<div class="planNote">${icon("info", 17)}<span>主机正在使用<b>${modeName()}</b>，选择上面任一策略会改用多路加速。</span><button type="button" class="linkbtn" data-page="settings">网络模式</button></div>` : ""}`;
}
function assistDetail(a) {
  const names = (ids) => ids.map((id) => named(id)?.Name).filter(Boolean);
  const groups = [
    ["协助", names(a.helpers), "good", "空闲且已共享"],
    ["忙碌", names(a.busy), "warn", "保留自己的网络"],
    ["未知", names(a.unknown), "", "尚未确认忙闲"],
  ].filter(([, list]) => list.length);
  if (!groups.length) return "";
  return `<div class="assistDetail">${groups.map(([k, list, kind, why]) => `<div><span class="tag ${kind || "neutral"}">${k} ${list.length}</span><span title="${esc(list.join("、"))}">${esc(list.join("、"))}</span><small>${why}</small></div>`).join("")}</div>`;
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
 <span class="modeIcon">${icon(i, 20)}</span><span><b>${modeName(k)}</b><small>${esc(sub)}</small></span>
 ${selected === k ? `<i class="checked">${icon("check", 13)}</i>` : ""}</button>`,
    )
    .join("")}</div>`;
}
// All geometry uses CSS pixels. An SVG without a viewBox keeps type,
// strokes and markers independent of the card's aspect ratio.
const plotResize = window.ResizeObserver ? new ResizeObserver(() => drawPlot()) : null;
if (!plotResize) window.addEventListener("resize", drawPlot);
let observedPlot;
const hasExitData = () => S.Mode === "pool" && [...tracks.values()].some((k) => k.counted);
const chartSource = () => (hasExitData() && source !== "host" ? "exits" : "host");
function drawPlot() {
  const el = $("#plot");
  if (!el || !S) return;
  const width = el.clientWidth, height = el.clientHeight;
  if (width < 130 || height < 70) return;
  const exits = chartSource() === "exits", list = exits ? exitSamples : samples;
  const keys = exits ? [["v", "出口合计", "var(--accent)"]] : [["rx", "接收", "var(--accent)"], ["tx", "发送", "var(--teal)"]];
  const live = S.Online && linkState() === "ok" && list.length && mono() - last(list).t <= GAP;
  // A silent source keeps its place in time instead of sliding along with now.
  const k = unitScale(), now = live ? last(list).t : mono(), range = period * 1000;
  const sel = list.filter(v => v.t >= now - range);
  const peak = Math.max(0.04, ...sel.flatMap(v => keys.map(([key]) => v[key] / k)));
  const rows = height < 170 ? 3 : 4;
  const rough = peak * 1.05 / rows;
  const base = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10].find(v => v * base >= rough) * base;
  const ticks = Array.from({length: rows + 1}, (_, i) => String(Number((i * step).toFixed(3))));
  const left = Math.max(30, 10 + 7.5 * Math.max(...ticks.map(v => v.length)));
  const w = width - left - 7, top = 10, h = height - top - 26;
  const x = t => left + w * (1 - (now - t) / range);
  const y = v => top + h * (1 - v / k / (step * rows));
  const grid = ticks.map((v,i) => {
    const at = top + h * (1 - i / rows);
    return `<line x1="${left}" x2="${left+w}" y1="${at}" y2="${at}" stroke-dasharray="${i ? "3 4" : "none"}"/>
      <text x="${left-9}" y="${at+4}" text-anchor="end">${v}</text>`;
  }).join("");
  const count = w < 330 ? 2 : period === 300 ? 5 : 4;
  const times = Array.from({length: count+1}, (_,i) => {
    const sec = period * (count-i) / count;
    const label = !sec ? "现在" : sec < 60 ? "−" + sec + " 秒" : sec % 60 ? "−" + Math.floor(sec/60) + " 分 " + sec%60 + " 秒" : "−" + sec/60 + " 分钟";
    return `<text x="${left+w*i/count}" y="${height-5}" text-anchor="${!i ? "start" : i===count ? "end" : "middle"}">${label}</text>`;
  }).join("");
  const runs = [];
  for (const v of sel) {
    const run = last(runs);
    if (!run || v.gap || v.t - last(run).t > GAP) runs.push([v]);
    else run.push(v);
  }
  function series([key,, color]) {
    const fill = `<defs><linearGradient id="${key}fill" x2="0" y2="1"><stop stop-color="${color}" stop-opacity=".18"/><stop offset="1" stop-color="${color}" stop-opacity=".01"/></linearGradient></defs>`;
    return fill + runs.map(run => {
      if (run.length === 1) return `<circle cx="${x(run[0].t)}" cy="${y(run[0][key])}" r="2" fill="${color}"/>`;
      const points = run.map(v => x(v.t).toFixed(1)+","+y(v[key]).toFixed(1)).join(" ");
      return `<polygon fill="url(#${key}fill)" points="${x(run[0].t).toFixed(1)},${top+h} ${points} ${x(last(run).t).toFixed(1)},${top+h}"/>
      <polyline points="${points}" stroke="${color}" stroke-linejoin="round" stroke-linecap="round" stroke-width="2" fill="none"/>`;
    }).join("") + (live ? `<circle cx="${x(last(sel).t)}" cy="${y(last(sel)[key])}" r="4" stroke="var(--panel)" stroke-width="1.6" fill="${color}"/>` : "");
  }
  el._axis = { left, w, x, y, top, h, sel, k, now, range, keys };
  el.querySelector("svg").innerHTML = `<g class="grid">${grid}${times}</g>${keys.map(series).join("")}${sel.length ? "" : `<text x="${left+w/2}" y="${top+h/2}" text-anchor="middle">正在收集数据</text>`}`;
  plotHover();
}
function plotPoint() {
  const a = $("#plot")?._axis;
  if (!a?.sel.length) return null;
  if (pin != null) return a.sel.reduce((p, v) => Math.abs(p.t-pin) < Math.abs(v.t-pin) ? p : v);
  if (hover == null) return null;
  const scale = (hover - $("#plot").getBoundingClientRect().left - a.left) / a.w;
  if (scale < 0 || scale > 1) return null;
  const t = a.now - (1-scale)*a.range;
  const point = a.sel.reduce((p,v) => Math.abs(p.t-t)<Math.abs(v.t-t) ? p : v);
  return Math.abs(point.t-t) > Math.max(2500, period*16) ? null : point;
}
const plotText = (p, keys) => new Date(p.at).toLocaleTimeString("zh-CN",{hour12:false}) + "，" + keys.map(([key,label]) => label + " " + rateText(p[key]) + " " + unit).join("，");
function plotHover() {
  const el = $("#plot");
  if (!el?._axis) return;
  const cursor = el.querySelector(".cursor"), point = plotPoint();
  cursor.hidden = !point;
  if (!point) return;
  const {x,y,top,h,keys} = el._axis;
  const pos = x(point.t);
  cursor.style.left = pos+"px";
  cursor.style.height = h+"px";
  const tip = cursor.firstElementChild;
  tip.innerHTML = `<time>${new Date(point.at).toLocaleTimeString("zh-CN",{hour12:false})}</time>` +
    keys.map(([name,label]) => `<span><i class="dot ${name}"></i>${label}<b>${rateText(point[name])} ${esc(unit)}</b></span>`).join("") +
    (point.of > point.n ? `<span>含 ${point.n} / ${point.of} 条出口</span>` : "");
  const offset = pos+tip.offsetWidth+12 < el.clientWidth ? 12 : -tip.offsetWidth-12;
  tip.style.left = Math.max(-pos,Math.min(el.clientWidth-tip.offsetWidth-pos,offset))+"px";
  const marks = cursor.querySelectorAll("i.mark");
  keys.forEach(([key,, color], i) => { marks[i].style.top = (y(point[key])-top)+"px"; marks[i].style.background = color; });
  marks[1].hidden = keys.length < 2;
}
function plotKey(e) {
  const list = $("#plot")?._axis?.sel;
  if (!list?.length || !["ArrowLeft","ArrowRight","Home","End","Escape"].includes(e.key)) return false;
  if (e.key === "Escape" && pin == null) return false;
  e.preventDefault();
  const now = pin == null ? list.length : list.indexOf(plotPoint());
  if (e.key === "Escape") pin = null;
  else pin = list[e.key === "Home" ? 0 : e.key === "End" ? list.length-1 : Math.max(0, Math.min(list.length-1, now + (e.key === "ArrowLeft" ? -1 : 1)))].t;
  plotHover();
  $("#plot-read").textContent = pin == null ? "" : plotText(plotPoint(), $("#plot")._axis.keys);
  return true;
}
// One finding at a time, worst first. These are observations, never a cause.
function finding(route = routeState(), share = contribution()) {
  const now = mono(), link = linkState(), age = Math.round(serviceAge() / 1000);
  if (link === "lost") return ["bad", "无法连接本机服务。下方是最后一次收到的数据。"];
  if (link === "delayed") return ["warn", `本机服务响应延迟，显示的是约 ${age} 秒前的数据。`];
  if (!S.Online) return ["bad", "主机已离线，正在等待重新连接。配对保留。"];
  if (S.Issue) return ["warn", S.Issue];
  if (switching()) return null;
  if (route.off) return null;
  if (route.warn || (!route.active && route.note)) return ["warn", route.note];
  const pool = S.Mode === "pool";
  const stale = pool ? available().filter((l) => !laneFresh(l.ID, now)).length : hostFresh(now) ? 0 : 1;
  if (pool && stale && stale === available().length) return ["warn", "出口数据延迟，正在等待新的采样。"];
  if (!pool && stale) return ["warn", "主机流量数据延迟，正在等待新的采样。"];
  const dns = available().filter((l) => dnsIssues.has(l.DNSIssue)).length;
  if (dns) return ["", `${dns} 条可用出口近期有站点解析受限，其他站点仍可使用。详见线路诊断。`];
  const active = lanes().some((l) => l.Active > 0) || S.Connections > 0 || S.Download?.Running;
  const heard = pool ? Math.max(0, ...[...tracks.values()].map((k) => k.last)) : hostBytesAt;
  const quiet = now - Math.max(heard, regimeAt);
  if (!active && quiet > 10000 && S.Connections === 0) return ["", "没有检测到下载任务。开始下载后会显示速率。"];
  if (active && quiet > 10000) return [S.Download?.Running ? "warn" : "", `已有连接，但 ${Math.floor(quiet / 5000) * 5} 秒没有收到数据。`];
  if (pool && forNewConnections().length === 1) return ["", "只有 1 条可用出口，无法叠加带宽。"];
  if (stale) return ["warn", `${stale} 条出口的数据延迟，合计暂未包含它们。`];
  const drop = slowdown(now);
  if (active && drop) return ["warn", `当前 ${rateText(drop[0])} ${unit}，低于近 5 分钟的高点 ${rateText(drop[1])} ${unit}。`];
  if (share.complete)
    for (const d of devices()) if ((share.by.get(d.ID) || 0) / share.total >= 0.8 && devices().length > 1) return ["", `目前主要由 ${d.Name} 提供带宽。`];
  return null;
}
function slowdown(now = mono()) {
  const list = exitSamples.filter((v) => v.t >= regimeAt && v.n === v.of);
  if (chartSource() !== "exits" || !list.length || now - list[0].t < 60000) return null;
  const mean = (from, to) => {
    const part = list.filter((v) => v.t > from && v.t <= to);
    return part.length >= 3 && last(part).t - part[0].t >= 7000 ? part.reduce((n, v) => n + v.v, 0) / part.length : null;
  };
  const near = mean(now - 15000, now), before = mean(now - 30000, now - 15000);
  let peak = 0;
  for (let end = now - 30000; end > list[0].t; end -= 5000) peak = Math.max(peak, mean(end - 15000, end) ?? 0);
  return near != null && before != null && peak >= 2 && near < peak / 2 && before < peak / 2 ? [near, peak] : null;
}
function telemetry(share) {
  const exits = chartSource() === "exits";
  const live = S.Online && linkState() !== "lost";
  const point = exitNow(), host = live && hostFresh() ? latest : null;
  const note = finding(routeState(), share);
  const figures = exits
    ? [
        ["出口合计", point ? rateText(point.v) : "—", "v"],
        [share.seconds >= 15 ? `${share.seconds} 秒均速` : "均速", rateText(share.average), ""],
        ["有新数据", live ? `${share.moving} / ${available().length}` : "—", ""],
      ]
    : [
        ["接收", host ? rateText(host.rx) : "—", "rx"],
        ["发送", host ? rateText(host.tx) : "—", "tx"],
        ["连接数", live ? esc(known(S.Connections)) : "—", ""],
      ];
  const partial = exits && point && point.of > point.n ? `合计含 ${point.n} / ${point.of} 条出口。` : "";
  return `<div class="cardtitle">${hasExitData() ? segment("source", [["exits", "出口合计"], ["host", "主机流量"]], exits ? "exits" : "host", "速率口径") : `<h3>${S.Unified || S.ControlOnly ? "主机流量" : "实时流量"}</h3>`}<span class="spacer"></span>
 ${btn("period", period / 60 + " 分钟", "", "tiny", "", `aria-label="时间范围 ${period / 60} 分钟，点击切换"`)}${btn("unit", unit, "", "tiny blue", "", `aria-label="单位 ${unit}，点击切换"`)}</div>
 <div class="numbers">${figures.map(([n, v, c]) => `<div><small>${c ? `<i class="dot ${c}"></i>` : ""}${n}</small><strong>${v}</strong></div>`).join("")}</div>
 ${note ? `<div class="finding ${note[0]}">${icon("info", 16)}<span>${esc(note[1])}</span>${note[0] ? '<button type="button" class="linkbtn" data-page="diagnose">看原因</button>' : ""}</div>` : ""}
 <div id="plot" data-keep tabindex="0" role="group" aria-label="速率曲线，用左右方向键逐点查看"><svg aria-hidden="true"></svg>
 <div class="cursor" hidden><div></div><i class="mark"></i><i class="mark"></i></div></div><span id="plot-read" class="sr" aria-live="polite" data-keep></span>
 <div class="cardfoot"><span>${exits ? esc(partial) + "按出口接收量计算，可能含其他应用和协议开销" : "主机本次接收　" + known(S.Rx, size)}</span><span class="spacer"></span>${btn("access", classic() || systemLocal() ? "系统加速" : backendName(S.Backend), "link", "linkbtn")}</div>`;
}
function laneReading(lane, mbps) {
  if (!lane.Available) return lane.RetrySeconds ? lane.RetrySeconds + " 秒后重试" : lane.Status || "未连接";
  if (mbps == null) return laneFresh(lane.ID) ? "正在采样" : "数据延迟";
  if (mbps > 0) return rateText(mbps);
  if (S.Unified && !lane.ID.startsWith("system-")) {
    if (lane.Active) return "等待数据";
    if (lane.Status === "目标无响应") return "目标无响应";
    if (lane.Status === "目标连接失败") return "目标未连通";
    return "等待新连接";
  }
  return fmt(0);
}
function exits(share) {
  const online = devices().filter((d) => d.Online).length;
  const connected = S.Online && linkState() === "ok";
  setHTML(
    $("#membersHead"),
    `<h3>设备与贡献</h3><small id="device-count">${connected ? `${online} / ${devices().length} 在线` : devices().length + " 台"}</small><span class="spacer"></span><button type="button" class="iconbtn" data-act="search" aria-label="搜索设备" title="搜索设备 Ctrl + K" aria-expanded="${!$(".searchBox").hidden}">${icon("search")}</button>${member() ? "" : `<button type="button" class="iconbtn" id="side-add" data-act="pair" aria-label="添加设备" title="添加设备">${icon("plus")}</button>`}`,
  );
  setHTML($("#membersInfo"), `<span>${esc(share.label)}</span><span class="spacer"></span><span>${S.Mode === "pool" ? "" : "瞬时 · "}${unit}</span>`);
  setHTML($("#memberFilter"), segment("member-kind", [["all", "全部"], ["ready", "可接收"], ["share", "共享中"], ["offline", "离线"]], memberKind, "筛选设备"));
  renderMembers(share);
  setHTML(
    $("#membersFoot"),
    `<span>${autoOn() ? "新连接可用" : "可用出口"} ${connected ? forNewConnections().length : "—"} / ${lanes().length}</span><span class="spacer"></span><button type="button" data-page="diagnose" class="linkbtn">查看诊断${icon("arrow", 14)}</button>`,
  );
}
// Rows never jump: host, this machine, then the order devices first appeared.
const memberOrder = new Map();
function orderedDevices() {
  for (const d of devices()) if (!memberOrder.has(d.ID)) memberOrder.set(d.ID, memberOrder.size);
  const rank = (d) => (d.ID === S.HostID ? -2 : d.ID === S.LocalID ? -1 : memberOrder.get(d.ID));
  return [...devices()].sort((a, b) => rank(a) - rank(b));
}
function memberReading(own) {
  if (!S.Online || linkState() === "lost") return ["—", true];
  if (!own.length) return ["—", true];
  const live = own.filter((l) => l.Available),
    rates = live.map((l) => laneRate(l.ID)).filter((v) => v != null);
  if (live.length && rates.length && rates.some((v) => v > 0)) return [rateText(rates.reduce((n, v) => n + v, 0)), false];
  const text = laneReading(live[0] || own[0], live.length ? (rates.length ? 0 : null) : null);
  return [text, Number.isNaN(Number(text))];
}
function memberRow(d, own, share, route) {
  const [reading, word] = memberReading(own);
  const pct = share.ready && own.length ? (100 * (share.by.get(d?.ID ?? "") || 0)) / share.total : null;
  const status = d ? deviceStatus(d, route) : "未能对应到组内设备";
  const receiving = d && route.active && d.ID === S.Target;
  const clients = autoOn() && d?.Platform === "OpenWrt" && !receiving && devices().filter((v) => v.Platform === "OpenWrt").length === 1 ? assist()?.clients : null;
  const who = d ? (d.ID === S.LocalID ? "本机" : d.ID === S.HostID ? "主机" : "") : "";
  const single = d && own.length === 1;
  return `<div class="memberRow ${receiving ? "receiving" : ""} ${single ? "oneLane" : ""}" data-key="${esc(d?.ID ?? "orphan")}"><button type="button" class="member" data-act="${d ? "device" : "orphan"}" data-value="${esc(d?.ID ?? "")}">
 ${d ? deviceIcon(d) : `<span class="platform">${icon("hub", 17)}</span>`}<span class="person"><b><span title="${esc(d?.Name ?? "未归属出口")}">${esc(d?.Name ?? "未归属出口")}</span>${who ? `<em>${who}</em>` : ""}</b><small><i class="dot ${!d || d.Online ? (/忙碌|未知|暂不|未就绪|等待|延迟/.test(status) ? "mid" : "up") : ""}"></i><span>${esc(status)}${clients != null ? ` · ${clients} 台终端` : ""}</span></small></span>
 ${single ? `</button><button type="button" class="laneRate" data-act="lane" title="查看出口详情" aria-label="${esc(d.Name)} 的出口详情，${esc(reading)}${word ? "" : " " + esc(unit)}" data-value="${esc(own[0].ID)}">` : ""}
 <span class="reading"><strong class="${word ? "word" : ""}">${esc(reading)}</strong><small>${pct == null ? (own.length ? "" : "不参与") : pct.toFixed(pct >= 99.95 || !pct ? 0 : 1) + "%"}</small></span>${icon("arrow", 15)}${pct == null ? "" : `<span class="bar"><i style="width:${pct.toFixed(1)}%"></i></span>`}</button>${
   own.length > 1 || !d
     ? `<details class="laneList"><summary>${own.filter((l) => l.Available).length} / ${own.length} 条出口可用</summary>${own
         .map(
           (l) =>
             `<button type="button" class="lane" data-act="lane" data-value="${esc(l.ID)}"><i class="dot ${l.Available ? "up" : ""}"></i><span>${esc(l.Name)}</span><b>${esc(laneReading(l, laneRate(l.ID)))}</b></button>`,
         )
         .join("")}</details>`
     : ""
 }</div>`;
}
function renderMembers(share = contribution()) {
  const box = $("#members");
  if (!box) return;
  const route = routeState(),
    q = memberText.trim().toLowerCase(),
    filtered = q || memberKind !== "all";
  const match = { all: () => true, ready: (d) => d.Online && d.Ready, share: (d) => d.Online && d.Share, offline: (d) => !d.Online }[memberKind];
  const list = orderedDevices().filter((d) => (d.Name + " " + (d.Platform || "")).toLowerCase().includes(q) && match(d));
  const shown = filtered || memberAll ? list : list.slice(0, 6);
  const lost = lanes().filter((l) => !named(l.Owner));
  setHTML(
    box,
    shown.map((d) => memberRow(d, lanes().filter((l) => l.Owner === d.ID), share, route)).join("") +
      (lost.length && !filtered ? memberRow(null, lost, { ...share, by: new Map([["", [...share.by].reduce((n, [id, v]) => n + (named(id) ? 0 : v), 0)]]) }, route) : "") +
      (list.length ? "" : empty(filtered ? "没有匹配的设备" : "等待主机连接", filtered ? "search" : "link")) +
      (list.length > 6 && !filtered ? btn("member-all", memberAll ? "收起" : `显示全部 ${list.length} 台`, "", "linkbtn more") : ""),
  );
}
function overview() {
  if (!$("#overview")) {
    body.innerHTML = `<div id="overview" class="wrap"><section id="shareStrip" class="strip" hidden></section><section id="mainHero" class="hero"></section><section id="planPanel" aria-label="加速策略"></section>
<div class="columns"><section class="card telemetry"></section><section class="card exits"><div id="membersHead" class="cardtitle"></div><div class="searchBox" hidden><input id="find" type="search" placeholder="搜索设备名称或系统" autocomplete="off" maxlength="40" aria-label="搜索设备"><div id="memberFilter"></div></div><div id="membersInfo"></div><div id="members"></div><div id="membersFoot" class="cardfoot"></div></section></div></div>`;
    $("#find").value = memberText;
    $(".searchBox").hidden = !memberText && memberKind === "all";
  }
  const share = contribution();
  $("#shareStrip").hidden = !canShareHere();
  if (canShareHere()) setHTML($("#shareStrip"), shareStrip());
  setHTML($("#mainHero"), hero());
  setHTML($("#planPanel"), strategy());
  setHTML($(".telemetry"), telemetry(share));
  exits(share);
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
  if (typeof S.RouterURL !== "string" || !/^https?:\/\//i.test(S.RouterURL)) return "";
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
// A host omits zero counters. Without any sign of the capability, zero is a guess.
const laneCounters = (l) =>
  S.Unified && !l.ID.startsWith("system-") && (l.ObservedMS > 0 || l.Attempts != null || l.DialFailures != null || l.NoReplies != null)
    ? { tries: l.Attempts || 0, fails: l.DialFailures || 0, silent: l.NoReplies || 0 }
    : null;
function diagnosticTable(list) {
  const cell = (k, v) => `<td data-label="${k}">${v}</td>`;
  return `${recentDNS(list)}<div class="scrollTable"><table><thead><tr><th>出口</th><th>状态</th><th>速率 · ${unit}</th><th>连接</th><th>累计接收</th><th>调度权重</th></tr></thead>
 <tbody>${list
   .map(
     (l) => `<tr data-key="${esc(l.ID)}"><td>${btn("lane", l.Name, "", "linkbtn", l.ID)}</td>${cell("状态", badge(l.Status || "未知", l.Available ? "" : "neutral"))}
 ${cell("速率 · " + unit, l.Available ? esc(rateText(laneRate(l.ID))) : "—")}${cell("连接", esc(known(l.Active)))}${cell("累计接收", known(l.Rx, size))}${cell("调度权重", known(l.Weight, (v) => Number(v).toFixed(2) + "×"))}</tr>`,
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
    ["角色", root ? "主机" : mine ? "本机" : "接入端"],
    ["当前状态", deviceStatus(d)],
    ["共享出口", !d.Online ? "离线，暂不可知" : d.Share ? "已开启" : "未开启"],
    ["往返时间", d.Online && !root && !classic() && !d.SystemDevice ? (d.RTT || "< 1") + " ms" : "—"],
    ["参考容量", "未测"],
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
  return `${pageHead("设备详情", "overview")}<section class="hero">${hero(d)}</section><div class="tabs">${tabs.map(([k, t]) => btn("tab", t, "", activeTab === k ? "active" : "", k)).join("")}</div><section class="card flat">${data}</section>`;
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
        btn("backend", "选择方式", "settings", "secondary", "", canChangeBackend() ? "" : "disabled"),
        "switch",
      );
  const sharing = canShareHere()
    ? cardRow("共享本机出口", shareText(), toggle(S.Share, "共享本机出口", busyOp === "share" ? "disabled" : ""), "share")
    : "";
  let group = S.Unified
    ? cardRow("我的设备", devices().length + " 台设备 · " + available().length + " 条可用出口", btn("group", S.LocalHost ? "添加设备" : "管理设备组", "hub"), "hub")
    : cardRow(S.SystemView ? "系统加速" : member() ? "已加入设备组" : "主机与配对", S.SystemView ? "查看和管理已配对的系统线路。" : "在主机生成二维码，其他设备扫码或粘贴连接码加入。", btn("group", "管理设备组", "hub"), "hub");
  if (home)
    group += cardRow(
      "设备配对",
      S.Listen ? "配对入口已开启，监听私有网卡。" : S.SavedListen ? "已保存监听设置，当前未连接。可重试或关闭监听。" : "仅本机可访问，创建邀请后开放配对。",
      `<div class="buttons">${(S.Listen || S.SavedListen) && devices().length === 1 ? btn("closehub", "关闭监听") : ""}${btn("pair", "添加设备", "plus")}</div>`,
      "computer",
    );
  if (member() && !systemLocal())
    group += cardRow("退出设备组", "会通知主机移除此设备。离线退组后，可在主机手动移除。", btn("leave", "退出设备组", "", "danger"), "power");
  const b = S.Bridge || {};
  const allow = can() ? "" : "disabled";
  return `${pageHead("设置")}<section class="card options"><h3>网络模式</h3>
 ${S.Manage ? hint(can() ? "日常使用总览里的两个策略即可。这里可直接切换底层模式。" : "等待主机就绪后可更改。") + modes() : hint("当前模式：" + modeName() + "。由主机管理。")}
 ${S.Manage && S.Online && (S.Mode !== "off" || autoOn()) ? cardRow("恢复原网络", "停止加速并退出空闲互助，配对保留。", btn("mode", "恢复原网络", "power", "secondary", "off", allow), "power") : ""}
 ${cardRow(modeName("rules") + "名单", classic() || S.Unified ? "决定哪些下载程序使用指定线路。" : "决定哪些域名使用组内出口。", '<button type="button" class="secondary" data-page="rules">查看名单</button>', "rules")}
 ${cardRow("调度算法 · " + (S.Policy || "未知"), "决定新连接怎样分到各条出口，不影响由谁接收。", S.Manage ? btn("policy", "选择算法", "switch", "secondary", "", allow) : "", "hub")}
 ${home ? cardRow("主机出口", S.Extra?.length ? `已选择 ${S.Extra.length} 张网卡` : "使用系统默认出口。", btn("interfaces", "选择网卡", "wifi"), "wifi") : ""}</section>
 <section class="card options"><h3>本机</h3>
 ${cardRow(S.Name, role(), btn("rename", "重命名", "edit"), "computer")}${sharing}${connection}</section>
 <section class="card options"><h3>设备组</h3>${group}</section>
 <section class="card options"><h3>路由与联动</h3>
 ${cardRow("路由管理", S.RouterURL ? "管理入口只保存在这台设备上。" : "保存路由器的局域网管理地址。", right, "router")}
 ${cardRow("米家开关 · 可选", b.Enabled ? b.State + " · " + (b.Active ? "已开启加速" : "未接管") + (b.Last ? " · " + b.Last : "") : "未启用，未连接第三方服务。", btn("switch-info", "查看详情", "arrow"), "cloud")}
 </section><section class="card options"><h3>外观与应用</h3>
 ${cardRow("外观模式", themeText, btn("themes", "选择主题", "moon"), "sun")}
 ${cardRow("速率单位", "当前 " + unit + "。1 MB/s 等于 8 Mbps。", btn("unit", "切换为 " + (unit === "Mbps" ? "MB/s" : "Mbps"), "switch"), "pulse")}
 ${cardRow("软件更新", updateSummary(), btn("update-check", updateWaiting() ? "查看更新" : "检查更新", "sync"), "sync")}
 ${cardRow("运行记录", "导出当前会话的 CSV 文件。", btn("export", "导出 CSV", "down"), "history")}
 ${cardRow("关于汇流", "LinkFlow " + S.Version + " · MIT", btn("about", "关于", "info"), "info")}
 ${cardRow("退出汇流", classic() ? "停止本机控制台，保留远端主机当前状态。" : "停止本机服务，释放临时接入。", btn("quit", "退出", "power", "danger"), "power")}</section>`;
}
function renderEvents() {
  if (!$("#events")) {
    body.innerHTML = `<div class="wrap" id="events"><div class="pageHead"><h2>诊断</h2><span class="spacer"></span>${pageTabs()}</div><section class="card"><div class="tools"><input id="event-filter" type="search" placeholder="搜索运行记录" aria-label="搜索运行记录" maxlength="60"><select id="filter-kind" aria-label="事件类型"></select><span class="spacer"></span>${btn("export", "导出 CSV", "down")}</div><div id="event-rows"></div></section></div>`;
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
function diagnosis() {
  const link = linkState(), live = link === "ok" && S.Online, share = contribution();
  const note = finding(routeState(), share);
  const busyLanes = lanes().filter((l) => l.Active > 0).length;
  const counts = lanes().map(laneCounters).filter(Boolean);
  const total = (k) => counts.reduce((n, c) => n + c[k], 0);
  const facts = [
    ["有没有任务", !live ? "状态未更新，暂时无法判断" : S.Connections == null ? "主机没有提供连接数" : S.Connections || busyLanes ? `${S.Connections} 个连接，${busyLanes} 条出口有活跃连接` : "没有检测到连接"],
    ["本机下载", S.Download?.Running ? S.Download.State || "正在下载" : "没有正在进行的文件"],
    ["有没有回复", !live ? "等待重新连接" : counts.length ? `共享出口累计尝试 ${total("tries")} 次，建连失败 ${total("fails")} 次，无响应 ${total("silent")} 次` : "这些出口不提供回复计数"],
    ["哪些线路在传", !live ? "等待重新连接" : S.Mode === "pool" ? `可用 ${available().length} 条，近 10 秒有新数据 ${share.moving} 条` : `可用 ${available().length} 条，当前模式不统计出口贡献`],
  ];
  const tools = (S.SystemView || systemLocal()) && S.Tools?.includes("diagnostics");
  const auto = assist();
  return `<div class="pageHead"><h2>诊断</h2><span class="spacer"></span>${pageTabs()}</div>
 <section class="card"><div class="cardtitle"><h3>现在的情况</h3></div><div class="finding wide ${note?.[0] ?? "good"}">${icon(note ? "info" : "check", 17)}<span>${esc(note?.[1] || (S.Pending || S.Busy ? "主机正在调整线路，等待确认。" : S.Mode === "off" ? "当前使用原网络，没有启用加速。" : "没有发现需要处理的异常。"))}</span></div>
 <div class="facts">${facts.map(([k, v]) => `<div><span>${k}</span><b>${esc(v)}</b></div>`).join("")}</div>${hint("这些数据能说明哪里没有传输，不能确定是服务器、路由还是线路限速造成的。")}</section>
 <section class="card"><div class="cardtitle"><h3>出口状态</h3><div class="spacer"></div>${btn("unit", unit, "", "tiny blue")}</div>${lanes().length ? diagnosticTable(lanes()) : empty("暂无出口", "hub")}
 ${hint("可用表示已具备分配条件。实际速度受目标服务器、接入方式和各条线路的共享带宽影响。")}</section>
 <section class="card options"><h3>连接概况</h3>
 ${cardRow(`${live ? devices().filter((d) => d.Online).length : "—"} / ${devices().length} 台设备在线`, S.Issue || S.Note || "检测已配对设备的响应，清除线路重试等待。", S.Manage ? btn("check", "检测线路", "pulse", "secondary", "", can() ? "" : "disabled") : "", "pulse")}
 ${cardRow("空闲互助 · " + assistPhase(auto).label, assistPhase(auto).note, "", "assist")}
 ${cardRow("调度算法 · " + (S.Policy || "未知"), S.Adaptive ? "根据近期传输速度和活跃连接分配新连接。" : "在可用线路之间轮流分配。", S.Manage ? btn("policy", "选择算法", "switch", "secondary", "", can() ? "" : "disabled") : "", "hub")}
 ${tools ? cardRow("下载诊断", "查看 Steam 连接和各条线路的流量。", btn("tool", "打开", "external", "secondary", "diagnostics"), "down") : ""}</section>
 <section class="card options"><h3>运行信息</h3>${cardRow("已运行 " + elapsed(S.Started), statusNote(), "", "time")}</section>`;
}
function renderPage() {
  if (page === "downloads") {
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
  if (page === "diagnose") html = diagnosis();
  if (page === "rules") {
    const old = classic() || S.Unified;
    html = `${pageHead(modeName("rules"), "settings")}<section class="card options"><h3>${modeName("rules")}</h3>
  ${cardRow(old ? "沿用主机的下载程序名单" : "使用域名及其子域名匹配", old ? S.SystemView || systemLocal() ? "下载程序使用指定线路，其余程序沿用主机规则。" : "请在主机上编辑名单。" : "主机代理将匹配的连接分给可用出口，其他连接走默认网络。", btn("mode", S.Mode === "rules" ? "恢复原网络" : "启用分流", "rules", "primary", S.Mode === "rules" ? "off" : "rules", can() ? "" : "disabled"), "rules")}${S.Manage ? "" : hint("需要主机管理权限才能启用。")}</section>`;
    if (S.SystemView || systemLocal()) {
      html += `<section class="card"><div class="cardtitle"><h3>自定义下载程序</h3><span class="spacer"></span>${S.Manage ? btn("apps","编辑名单","edit","secondary","",can() ? "" : "disabled") : ""}</div>
        <div class="domain-list">${(S.Extra || []).map((v) => `<code>${esc(v)}</code>`).join("") || empty("只使用主机内置名单", "rules")}</div></section>`;
    }
    if (!old)
      html += `<section class="card"><div class="cardtitle"><h3>域名名单</h3><small>${doms.length} / 256</small><div class="spacer"></div>${S.Manage ? btn("domains", "编辑名单", "edit", "secondary", "", can() ? "" : "disabled") : ""}</div>
  <div class="domain-list">${doms.map((v) => `<code>${esc(v)}</code>`).join("") || empty(S.Manage ? "暂未添加域名" : "需要主机管理权限")}</div>
  <p class="hint">应用需要把域名交给代理。只收到 IP 地址时，无法按域名匹配。</p></section>`;
  }
  if (page === "settings") html = settings();
  if (page === "device") html = renderDevice();
  if (!$("#other")) body.innerHTML = '<div id="other" class="wrap"></div>';
  setHTML($("#other"), html);
}
