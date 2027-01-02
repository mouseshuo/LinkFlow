"use strict";
const $ = (q) => document.querySelector(q);
const modal = $("#modal"),
  body = $("#body");
const esc = (x) =>
  String(x ?? "").replace(
    /[&<>"']/g,
    (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch],
  );
const pages = {
  overview: ["home", "网络总览"],
  rules: ["rules", "域名分流"],
  events: ["history", "运行记录"],
  diagnose: ["pulse", "线路诊断"],
  settings: ["settings", "偏好设置"],
  device: ["computer", "设备详情"],
};
const store = {
  get(k, d) {
    try {
      return localStorage.getItem("linkflow." + k) ?? d;
    } catch {
      return d;
    }
  },
  put(k, v) {
    try {
      localStorage.setItem("linkflow." + k, v);
    } catch {}
  },
};
let key = "",
  S = null,
  page = "overview",
  focusID = "",
  eventKind = "",
  eventText = "",
  activeTab = "detail",
  timer = 0,
  polling = false,
  busy = false;
let unit = store.get("unit", "Mbps"),
  period = Number(store.get("period", 60)),
  theme = store.get("theme", "auto");
let samples = [],
  latest = null,
  lastFrame = null,
  hover = null,
  lastUpdated = 0,
  lastError = 0,
  failures = 0;
const btn = (op, text, ico = "", cls = "secondary", value = "", extra = "") =>
  `<button type="button" class="${cls}" data-act="${op}" data-value="${esc(value)}" ${extra}>${ico ? icon(ico, 16) : ""}${esc(text)}</button>`;
const badge = (v, kind = "") => `<span class="pill ${kind}"><i class="dot"></i>${esc(v)}</span>`;
const tag = (v, kind = "") => `<span class="tag ${kind}">${esc(v)}</span>`;
const empty = (text, ico = "info") => `<div class="empty">${icon(ico, 24)}<span>${esc(text)}</span></div>`;
const fmt = (n) => Number(n || 0).toFixed(n >= 100 ? 0 : n >= 10 ? 1 : 2);
function size(n) {
  let i = 0;
  n = Math.max(0, Number(n) || 0);
  while (n >= 1024 && i < 4) {
    i++;
    n /= 1024;
  }
  return (i ? fmt(n) : n) + " " + ["B", "KB", "MB", "GB", "TB"][i];
}
function elapsed(t) {
  const seconds = Math.max(0, Math.floor((Date.now() - Date.parse(t)) / 1000) || 0);
  return [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
    .map((n) => String(n).padStart(2, "0"))
    .join(":");
}
const devices = () => S.Devices || [],
  lanes = () => S.Lanes || [],
  available = () => lanes().filter((l) => l.Available);
const host = () => devices().find((d) => d.ID === S.HostID),
  local = () => devices().find((d) => d.ID === S.LocalID);
const chosen = () =>
  devices().find((d) => d.ID === S.Pending) || devices().find((d) => d.ID === S.Target) || host() || local();
const classic = () => S.ControlOnly || S.Profile === "classic",
  member = () => S.Profile === "member";
const systemLocal = () => S.Unified && local()?.SystemDevice;
const can = () => S.Manage && S.Online && failures < 3 && !S.Busy && !S.Pending;
const role = () => (classic() ? S.LocalID === S.HostID ? "系统主机" : "控制端" : member() ? (S.Manage ? "控制端" : "接入端") : "主机");
const modeName = (m = S.Mode) =>
  ({
    off: "原网络",
    pool: "多路加速",
    local: classic() || S.Unified ? "本地双路" : "本地线路",
    rules: classic() || S.Unified ? "应用分流" : "域名分流",
  })[m] || "等待主机";
const backendName = (k) =>
  ({ manual: "本机代理", clash: "Clash Verge", router: "Linux 网关", classic: "系统加速" })[k] || "未设置";
const deviceIcon = (d) => `<span class="platform ${symbol(d)}">${icon(symbol(d), 17)}</span>`;
// Enabled describes this machine only. Remote targets and classic controllers
// report the applied state through the selected device.
function routeState() {
  if (failures >= 3) return { label: "未连接", note: "本机服务未响应，等待重新连接。" };
  if (!S.Online) return { label: "未连接", note: S.Issue || S.Note || "等待连接主机。" };
  if (!classic() && S.Issue) return { label: "待恢复", note: S.Issue, warn: true };
  if (S.Pending || S.Busy) return { label: "切换中", note: "正在切换，请等待设备确认。", warn: true };
  if (S.Mode === "off") {
    if (!classic() && S.Enabled) return { label: "待恢复", note: "正在恢复本机原网络。", warn: true };
    return { label: "原网络", off: true, note: S.Note || "使用原网络。选择设备后即可启用加速。" };
  }
  const target = devices().find((d) => d.ID === S.Target);
  if (!target?.Online) return { label: "未连接", note: "等待目标设备连接。" };
  if (!available().length) return { label: "加速暂停", note: "暂无可用出口，请检查线路或等待恢复。", warn: true };
  if (!target.Active || (!classic() && target.ID === S.LocalID && !S.Enabled))
    return { label: "待接入", note: "已选择目标，等待设备确认接入。", warn: true };
  return { label: modeName(), active: true };
}
function deviceStatus(d, route = routeState()) {
  if (!d.Online) return "离线";
  if (d.ID === S.Target && route.active) return "加速中";
  if (d.ID === S.Pending || (d.ID === S.Target && !route.off)) return route.label;
  if (d.ID === S.LocalID && !route.active && (!S.Online || S.Issue || failures >= 3)) return route.label;
  if (d.Status) return d.Status;
  if (S.Unified && d.Online && !d.SystemDevice && !d.Share) return "在线 · 未共享";
  if ((classic() || d.SystemDevice) && !d.Ready && d.Share) return "仅提供出口";
  if (!d.Ready) return "未就绪";
  if (d.Share && route.active && S.Mode === "pool" && available().some((l) => l.Owner === d.ID)) return "提供出口";
  return d.ID === S.HostID ? "主机在线" : "在线";
}
function setHTML(el, value) {
  if (!el || el._last === value) return;
  const prior = document.activeElement,
    restore = el.contains(prior) && prior.tagName === "BUTTON" && prior.matches(":focus-visible");
  const index = restore ? [...el.querySelectorAll("button")].indexOf(prior) : -1;
  const pos = el.scrollTop;
  el.innerHTML = value;
  el._last = value;
  if (index >= 0) {
    const next = el.querySelectorAll("button")[index];
    if (next?.dataset.act === prior.dataset.act && next.dataset.value === prior.dataset.value)
      next.focus({ preventScroll: true });
  }
  if (pos) el.scrollTop = pos;
}
function applyTheme() {
  const dark = theme === "auto" ? matchMedia("(prefers-color-scheme:dark)").matches : theme === "dark";
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  setHTML($("[data-act=theme]"), icon(dark ? "sun" : "moon"));
}
function notice(text, bad = false) {
  const el = $("#toast");
  clearTimeout(timer);
  el.textContent = text;
  el.hidden = false;
  el.classList.toggle("problem", bad);
  timer = setTimeout(() => (el.hidden = true), bad ? 5500 : 2600);
}
function end(text) {
  clearInterval(loop);
  if (modal.open) modal.close();
  $("#progress").textContent = text;
  $("#boot").hidden = false;
  $("#shell").hidden = true;
  try {
    sessionStorage.removeItem("linkflow.session");
  } catch {}
}
let view = "auto";
async function changeGroupView() {
  if (busy || !S.HasSystem) return;
  busy = true;
  try {
    const next = S.SystemView ? "group" : "system";
    const state = await call("state", null, key, next);
    view = next;
    S = state;
    samples = [];
    hover = latest = lastFrame = null;
    failures = 0;
    collect(state);
    body.innerHTML = "";
    $("#find").value = "";
    navigate("overview");
    if (next === "group") welcome();
  } catch (e) {
    warn(e.message);
  } finally {
    busy = false;
  }
}
async function call(route, data, token = key, scope = view) {
  let response;
  try {
    response = await fetch("/api/" + (scope === "system" && route !== "quit" ? "system/" : "") + route, {
      method: data != null ? "POST" : "GET",
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" },
      body: data == null ? null : JSON.stringify(data),
      cache: "no-store",
      redirect: "error",
      signal: AbortSignal.timeout?.(data?.Op === "join" ? 32000 : 24000),
    });
  } catch {
    throw Error("本机服务未响应，请检查汇流是否仍在运行");
  }
  if (response.status === 401) {
    end("控制台链接已过期，请从应用重新打开。");
    throw Error("请重新打开汇流");
  }
  if (route.endsWith(".csv") && response.ok) return response.blob();
  const result = await response.json();
  if (!response.ok) {
    const error = Error(result.Error || "操作没有完成");
    error.retryMobile = result.RetryMobile === true;
    throw error;
  }
  return result;
}
async function action(Op, params = {}, msg = "设置已保存", keep = false, onError = null) {
  if (busy) return;
  busy = true;
  document.body.classList.add("waiting");
  try {
    const answer = await call("action", { Op, ...params });
    await refresh(true);
    if (!keep && modal.open) modal.close();
    if (msg) notice(msg);
    return answer;
  } catch (e) {
    if (!onError?.(e)) warn(e.message);
    return null;
  } finally {
    busy = false;
    document.body.classList.remove("waiting");
  }
}
function warn(msg) {
  if (modal.open && $("#form-error")) {
    $("#form-error").textContent = msg;
  } else notice(msg, true);
}
async function copyText(value) {
  try {
    await navigator.clipboard.writeText(value);
  } catch {
    const el = document.createElement("textarea");
    el.value = value;
    (modal.open ? modal : document.body).append(el);
    el.select();
    const ok = document.execCommand("copy");
    el.remove();
    if (!ok) {
      warn("请选中文本后手动复制");
      return false;
    }
  }
  notice("已复制到剪贴板");
}
function collect(s) {
  const t = Date.now(),
    prev = lastFrame;
  if (prev && (prev.s.HostID !== s.HostID || prev.s.Online !== s.Online || prev.s.Unified !== s.Unified || s.Rx < prev.s.Rx || s.Tx < prev.s.Tx || t - prev.t > 8000)) {
    lastFrame = null;
    samples = [];
  }
  if (lastFrame && t - lastFrame.t < 550) return;
  // UI polls and member heartbeats can deliver a cached host sample several times.
  const stamped = s.SampleMS > 0 && s.Online;
  const delta = stamped && lastFrame?.s.SampleMS ? s.SampleMS - lastFrame.s.SampleMS : null;
  if (delta === 0) return;
  const dt = delta ?? (lastFrame ? t - lastFrame.t : 0);
  const rate = (a, b, ms = dt) => ms > 0 && ms <= 8000 ? Math.max(0, (a - b) * 0.008 / ms) : 0;
  const system = s.ControlOnly || s.Unified;
  const old = lastFrame?.s,
    byLane = {};
  for (const lane of s.Lanes || []) {
    const before = old?.Lanes?.find((v) => v.ID === lane.ID);
    const native = system && (!s.Unified || lane.ID.startsWith("system-"));
    const ms = lane.ObservedMS && before?.ObservedMS ? lane.ObservedMS - before.ObservedMS : dt;
    // Shared exits are counted at the host heartbeat, independently of the adapter poll.
    byLane[lane.ID] = native && (!before || !stamped || s.Mode !== "pool")
      ? Math.max(0, lane.Mbps || 0)
      : before ? rate(lane.Rx, before.Rx, ms) : 0;
  }
  latest = {
    t,
    rx: !s.Online ? 0 : system && (dt <= 0 || !stamped || s.Mode === "off") ? s.DownMbps : rate(s.Rx, old?.Rx),
    tx: !s.Online ? 0 : system ? s.UpMbps : rate(s.Tx, old?.Tx),
    byLane,
  };
  samples.push(latest);
  samples = samples.filter((v) => t - v.t <= 302000);
  lastFrame = { s, t };
}
async function refresh(force = false) {
  if (polling) {
    if (force) setTimeout(() => refresh(true), 175);
    return;
  }
  polling = true;
  try {
    const requested = view;
    let s = await call("state");
    if (requested !== view) return;
    if (view === "auto") {
      if (!s.Unified && s.Profile !== "member" && s.HasSystem && !s.Enabled && s.Mode === "off" && !s.Download?.Running) s = await call("state", null, key, "system");
      view = s.SystemView ? "system" : "group";
    }
    collect(s);
    S = s;
    lastUpdated = Date.now();
    failures = 0;
    $("#boot").hidden = true;
    $("#shell").hidden = false;
    render();
    if (window.LinkFlowAndroid) checkOnOpen();
  } catch (e) {
    failures++;
    if (!S) $("#progress").textContent = e.message;
    else if (failures > 2) {
      if (failures === 3 && !S.Solo) render();
      if (Date.now() - lastError > 10000) {
        lastError = Date.now();
        notice(e.message, true);
      }
    }
    if (!(e instanceof TypeError) && e.message.includes("请重新打开")) clearInterval(loop);
    if (e instanceof TypeError || e instanceof ReferenceError || e instanceof SyntaxError) console.error(e);
  } finally {
    polling = false;
  }
}
function navigate(where, id = "") {
  if (!pages[where]) return;
  page = where;
  focusID = id;
  activeTab = "detail";
  hover = null;
  if (modal.open) modal.close();
  document.body.classList.remove("menuopen");
  body.scrollTop = 0;
  render();
  body.focus({ preventScroll: true });
}
function renderMembers() {
  const route = routeState();
  const q = $("#find").value.trim().toLowerCase();
  $("#device-count").textContent = devices().length;
  $("#side-add").hidden = member();
  const list = devices().filter((d) => (d.Name + " " + d.Platform).toLowerCase().includes(q));
  const rows = list
    .map(
      (
        d,
      ) => `<button type="button" class="member ${page === "device" && d.ID === focusID ? "selected" : ""}" data-act="device" data-value="${esc(d.ID)}">
 ${deviceIcon(d)}<span class="person"><b>${esc(d.Name)}</b><small><i class="dot ${d.Online ? "up" : ""}"></i>${esc(deviceStatus(d, route))}</small></span>
 ${route.active && d.ID === S.Target ? icon("pulse", 16) : ""}</button>`,
    )
    .join("");
  setHTML($("#members"), rows || empty(q ? "没有匹配的设备" : "等待主机连接", q ? "search" : "link"));
}
function render() {
  if (!S) return;
  if (S.Solo) {
    renderStandalone();
    return;
  }
  if (!classic() || S.SystemView) pages.downloads = ["down", "多路下载"];
  else if (page === "downloads") page = "overview";
  if (page === "device" && !devices().some((d) => d.ID === focusID)) page = "overview";
  pages.rules[1] = modeName("rules");
  const links = classic() && !S.SystemView
    ? ["overview", "rules", "events", "diagnose"]
    : ["overview", "downloads", "rules", "events", "diagnose"];
  setHTML(
    $("#nav"),
    links
      .map(
        (k) =>
          `<button type="button" class="navitem ${page === k ? "selected" : ""}" data-page="${k}" ${page === k ? 'aria-current="page"' : ""}>${icon(pages[k][0])}${pages[k][1]}${k === "downloads" && S.Download?.Running ? '<i class="dot up"></i>' : ""}</button>`,
      )
      .join(""),
  );
  $("footer [data-page=settings]").classList.toggle("selected", page === "settings");
  $("#title").textContent = pages[page][1];
  setHTML($("#link-group"), icon("hub", 16) + "<span>" + esc(S.Unified && S.LocalHost ? "添加设备" : S.SystemView ? "设备组 · 系统加速" : "设备组") + "</span>");
  const route = routeState();
  setHTML($("#health"), badge(route.label, route.active ? "" : route.warn ? "warn" : "neutral"));
  $("[data-act=check]").disabled = !can();
  renderMembers();
  setHTML(
    $("#account"),
    `<span class="platform">${icon("computer", 16)}</span><b>${esc(S.Name)}</b><small>${role()}</small>`,
  );
  renderPage();
  const warning = S.Issue || (!route.active && !route.off);
  const count = available().length;
  const note =
    S.Issue ||
    route.note ||
    S.Note ||
    (!classic() && S.Mode === "pool" && count === 1
      ? "仅 1 条可用出口，无法叠加带宽。"
      : `可用出口 ${count} / ${lanes().length}。${!systemLocal() && S.Backend === "manual" && S.Target === S.LocalID ? "使用本机代理的应用可接入。" : "新连接按当前模式分配。"}`);
  setHTML(
    $("#status"),
    `<span class="safe ${warning ? "warning" : ""}">${icon(warning ? "info" : "shield", 15)}</span><span title="${esc(note)}">${esc(note)}</span><span class="spacer"></span>${icon("time", 14)}<time>${elapsed(S.Started)}</time>`,
  );
}
let loop;
async function boot() {
  document.querySelectorAll("[data-icon]").forEach((el) => (el.innerHTML = icon(el.dataset.icon)));
  applyTheme();
  matchMedia("(prefers-color-scheme:dark)").addEventListener("change", applyTheme);
  const ticket = location.hash.slice(1);
  if (ticket) history.replaceState(null, "", location.pathname);
  try {
    if (ticket) {
      const res = await call("session", {}, ticket);
      key = res.Key;
      try {
        sessionStorage.setItem("linkflow.session", key);
      } catch {}
    } else {
      try {
        key = sessionStorage.getItem("linkflow.session") || "";
      } catch {}
    }
    if (!key) {
      end("请从汇流应用打开控制台，或在终端执行 linkflow url。");
      return;
    }
    if (navigator.userAgent.includes("Windows")) {
      document.title = "汇流 LinkFlow · " + location.port;
      setTimeout(() => { document.title = S?.Name ? "汇流 LinkFlow · " + S.Name : "汇流 LinkFlow"; }, 3000);
    }
    bindActions();
    loop = setInterval(() => refresh(), 1100);
    await refresh();
  } catch (e) {
    end(e.message);
  }
}
window.addEventListener("DOMContentLoaded", boot);
