"use strict";
const $ = (q) => document.querySelector(q);
const modal = $("#modal"),
  body = $("#body");
const last = (list) => list[list.length - 1];
const esc = (x) =>
  String(x ?? "").replace(
    /[&<>"']/g,
    (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch],
  );
const pages = {
  overview: ["home", "总览"],
  downloads: ["down", "下载"],
  diagnose: ["pulse", "诊断"],
  settings: ["settings", "设置"],
  rules: ["rules", "域名分流"],
  events: ["history", "运行记录"],
  device: ["computer", "设备详情"],
};
// Older routes stay addressable. They only differ in which entry is lit.
const sections = { device: "overview", events: "diagnose", rules: "settings" };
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
  memberText = "",
  memberKind = "all",
  memberAll = false,
  activeTab = "detail",
  timer = 0,
  busy = false,
  busyOp = "",
  dialogSeq = 0;
let unit = store.get("unit", "Mbps"),
  period = Number(store.get("period", 60)),
  source = store.get("source", "exits"),
  theme = store.get("theme", "auto");
let hover = null,
  pin = null,
  lastError = 0,
  failures = 0;
// Monotonic time decides how old something is. Date is only used for labels.
const mono = () => globalThis.performance?.now?.() ?? Date.now();
let seenAt = 0,
  awakeAt = 0,
  tickAt = 0,
  lastSign = "",
  pollSeq = 0,
  stateSeq = 0,
  inflight = null;
const serviceAge = () => Math.max(0, mono() - Math.max(seenAt, awakeAt));
function linkState() {
  if (failures >= 3 || serviceAge() > 15000) return "lost";
  return serviceAge() > 5000 ? "delayed" : "ok";
}
const btn = (op, text, ico = "", cls = "secondary", value = "", extra = "") =>
  `<button type="button" class="${cls}" data-act="${op}" data-value="${esc(value)}" ${extra}>${ico ? icon(ico, 16) : ""}${esc(text)}</button>`;
const badge = (v, kind = "") => `<span class="pill ${kind}"><i class="dot"></i>${esc(v)}</span>`;
const tag = (v, kind = "") => `<span class="tag ${kind}">${esc(v)}</span>`;
const empty = (text, ico = "info") => `<div class="empty">${icon(ico, 24)}<span>${esc(text)}</span></div>`;
const unitScale = () => (unit === "Mbps" ? 1 : 8);
// Missing readings stay missing. Only a measured zero is printed as zero.
const rateText = (mbps) => {
  if (mbps == null || !Number.isFinite(Number(mbps))) return "—";
  const n = mbps / unitScale();
  return n > 0 && n < 0.005 ? "<0.01" : fmt(n);
};
const fileRate = (bytes) => rateText((Number(bytes) || 0) * 8e-6) + " " + unit;
const known = (v, format = (x) => x) => (v == null ? "—" : format(v));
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
const named = (id) => devices().find((d) => d.ID === id);
const classic = () => S.ControlOnly || S.Profile === "classic",
  member = () => S.Profile === "member";
const systemLocal = () => S.Unified && local()?.SystemDevice;
const pendingTarget = () => S.Pending || (S.Assist?.Mode === "auto" && S.Assist.Phase === "switching" && typeof S.Assist.Target === "string" ? S.Assist.Target : "");
const switching = () => !!(S.Busy || S.Pending || (S.Assist?.Mode === "auto" && S.Assist.Phase === "switching"));
const can = () => !!(S.Manage && S.Online && linkState() === "ok" && !switching());
const canChangeBackend = () => !!(S && linkState() === "ok" && !S.Enabled && !switching() && !systemLocal() && !classic());
const hasDownloads = () => !classic() || !!S.SystemView;
// Only the owner of an unmapped member may offer this machine's network.
const canShareHere = () =>
  !S.Solo && !!local() && S.LocalID !== S.HostID && !S.LocalHost && !systemLocal() && (S.Unified || (member() && !S.ControlOnly));
// Assist is optional. A host that omits it keeps the manual behaviour only.
function assist() {
  const a = S?.Assist;
  if (!a || typeof a !== "object") return null;
  const ids = (v) => (Array.isArray(v) ? v.filter((x) => typeof x === "string") : []);
  return {
    mode: a.Mode === "auto" || a.Mode === "manual" ? a.Mode : "unknown",
    available: a.Available === true,
    phase: String(a.Phase || ""),
    reason: String(a.Reason || ""),
    target: String(a.Target || ""),
    helpers: ids(a.Helpers),
    busy: ids(a.Busy),
    unknown: ids(a.Unknown),
    clients: Number.isInteger(a.RouterClients) && a.RouterClients >= 0 ? a.RouterClients : null,
  };
}
const autoOn = () => assist()?.mode === "auto";
// Keep existing transfers in telemetry even after a member becomes busy.
// Only the new-connection count follows the current idle policy.
function forNewConnections() {
  const a = assist();
  if (a?.mode !== "auto") return available();
  return available().filter((l) => l.Owner === S.Target || a.helpers.includes(l.Owner));
}
const canAssist = () => can() && assist()?.available === true;
const canLeaveAuto = () => !!(S.Manage && S.Online && linkState() === "ok" && autoOn());
function assistPhase(a = assist()) {
  if (!a) return { label: "需要升级", note: "当前主机还不支持空闲互助，请先升级主机上的汇流。", kind: "neutral" };
  if (a.mode === "unknown") return { label: "状态未知", note: a.reason || "主机返回了无法识别的策略状态。", kind: "warn" };
  if (a.mode === "manual")
    return a.available
      ? { label: "可开启", note: a.reason || "自动选一台需求最大的设备接收，空闲且已共享的成员协助。", kind: "neutral" }
      : { label: "暂不可用", note: a.reason || "主机暂时不能开启空闲互助。", kind: "neutral" };
  const learning = a.unknown.length > 0;
  const found = {
    manual: ["正在开启", "等待主机开始自动选择。", "warn"],
    waiting: learning
      ? ["正在学习", "还在了解各设备的使用情况，暂不调整。", "neutral"]
      : ["等待需求", "目前没有设备需要加速。", "neutral"],
    holding: ["保持当前", "暂时保持现在的接收端。", "neutral"],
    switching: ["正在调整", "正在更换接收端，等待设备确认。", "warn"],
    active: routeState().active ? ["互助中", a.helpers.length ? "空闲成员可为当前接收端提供带宽。" : "保留当前接收端，等待空闲设备加入。", ""] : ["等待确认", "主机已安排互助，等待接收端生效。", "warn"],
    unavailable: ["暂不可用", "自动互助暂时无法运行。", "warn"],
  }[a.phase] || ["状态未知", "主机返回了无法识别的互助阶段。", "warn"];
  return { label: found[0], note: a.reason || found[1], kind: found[2] };
}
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
  const link = linkState();
  if (link === "lost") return { label: "未连接", note: "本机服务未响应，等待重新连接。" };
  if (link === "delayed") return { label: "数据延迟", note: "本机服务响应变慢，正在重试。", warn: true };
  if (!S.Online) return { label: "未连接", note: S.Issue || S.Note || "等待连接主机。" };
  if (!classic() && S.Issue) return { label: "待恢复", note: S.Issue, warn: true };
  if (switching()) return { label: "切换中", note: "正在切换，请等待设备确认。", warn: true };
  if (S.Mode === "off") {
    if (!classic() && S.Enabled) return { label: "待恢复", note: "正在恢复本机原网络。", warn: true };
    return { label: "原网络", off: true, note: S.Note || "使用原网络。选择设备后即可启用加速。" };
  }
  const target = devices().find((d) => d.ID === S.Target);
  if (!target?.Online) return { label: "未连接", note: "等待目标设备连接。" };
  if (!forNewConnections().length && !(autoOn() && S.Connections > 0)) return { label: "加速暂停", note: "暂无可用出口，请检查线路或等待恢复。", warn: true };
  if (!target.Active || (!classic() && target.ID === S.LocalID && !S.Enabled))
    return { label: "待接入", note: "已选择目标，等待设备确认接入。", warn: true };
  return { label: modeName(), active: true };
}
function deviceStatus(d, route = routeState()) {
  if (linkState() !== "ok") return "数据延迟";
  if (!S.Online && d.ID !== S.LocalID) return "等待主机";
  if (!d.Online) return "离线 · 配对保留";
  if (d.ID === S.Target && route.active) return "接收加速";
  if (d.ID === pendingTarget()) return "等待确认";
  if (d.ID === S.Target && !route.off) return route.label;
  if (d.ID === S.LocalID && !route.active && (!S.Online || S.Issue)) return route.label;
  const auto = autoOn() ? assist() : null;
  if (auto?.busy.includes(d.ID)) return "忙碌 · 保留自己的网络";
  if (auto?.helpers.includes(d.ID)) return route.active && lanes().some((l) => l.Owner === d.ID && laneRate(l.ID) > 0) ? "空闲 · 正在协助" : "空闲 · 可协助";
  if (auto?.unknown.includes(d.ID)) return "忙闲未知";
  if (d.Status) return d.Status;
  if (S.Unified && !d.SystemDevice && !d.Share) return "在线 · 未共享";
  // Not ready describes this moment, never what the device is capable of.
  if ((classic() || d.SystemDevice) && !d.Ready && d.Share) return "共享中 · 暂不可接收";
  if (!d.Ready) return "未就绪";
  if (auto && d.Share) return "等待确认空闲";
  if (d.Share && route.active && S.Mode === "pool" && available().some((l) => l.Owner === d.ID)) return "提供出口";
  return d.ID === S.HostID ? "主机在线" : "在线";
}
// Patch in place. Replacing live markup every second drops taps that are still
// held down, resets inner scrolling and collapses opened details.
const nodeKey = (n) =>
  n.nodeType !== 1
    ? "#" + n.nodeType
    : [n.tagName, n.id, n.getAttribute("data-key"), n.getAttribute("data-act"), n.getAttribute("data-page"), n.getAttribute("data-value")].join("|");
function morph(from, to) {
  let at = from.firstChild;
  const list = [...to.childNodes],
    keys = list.map(nodeKey);
  const drop = () => {
    const gone = at;
    at = at.nextSibling;
    gone.remove();
  };
  list.forEach((next, i) => {
    while (at && nodeKey(at) !== keys[i] && !keys.includes(nodeKey(at), i + 1)) drop();
    if (!at || nodeKey(at) !== keys[i]) {
      from.insertBefore(next, at);
      return;
    }
    const hit = at;
    at = at.nextSibling;
    if (hit.nodeType !== 1) {
      if (hit.nodeValue !== next.nodeValue) hit.nodeValue = next.nodeValue;
      return;
    }
    if (hit.hasAttribute("data-keep")) return;
    for (const { name } of [...hit.attributes])
      if (!next.hasAttribute(name) && !(name === "open" && hit.tagName === "DETAILS")) hit.removeAttribute(name);
    for (const { name, value } of [...next.attributes])
      if (hit.getAttribute(name) !== value) hit.setAttribute(name, value);
    morph(hit, next);
  });
  while (at) drop();
}
function setHTML(el, value) {
  if (!el || el._last === value) return;
  const draft = document.createElement("template");
  draft.innerHTML = value;
  morph(el, draft.content);
  el._last = value;
}
function applyTheme() {
  const dark = theme === "auto" ? matchMedia("(prefers-color-scheme:dark)").matches : theme === "dark";
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  setHTML($("[data-act=theme]"), icon(dark ? "sun" : "moon"));
}
function notice(text, bad = false) {
  // A modal dialog lives in the top layer, above any toast.
  const inside = modal.open ? $("#dialog-status") : null;
  const el = inside || $("#toast");
  clearTimeout(timer);
  el.textContent = text;
  el.hidden = false;
  el.classList.toggle("problem", bad);
  timer = setTimeout(() => (el.hidden = true), bad ? 5500 : inside ? 4200 : 2600);
}
function end(text) {
  clearInterval(loop);
  clearInterval(watch);
  forgetInvite();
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
    stateSeq = ++pollSeq;
    seenAt = mono();
    failures = 0;
    receipt = null;
    forgetInvite();
    clearTelemetry();
    collect(state);
    body.innerHTML = "";
    memberText = "";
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
      signal: AbortSignal.timeout?.(data?.Op === "join" ? 32000 : route === "state" && data == null ? 10000 : 24000),
    });
  } catch {
    const error = Error("本机服务未响应，请检查汇流是否仍在运行");
    error.unsure = true;
    throw error;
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
async function action(Op, params = {}, msg = "设置已保存", keep = false, onError = null, onSent = null) {
  if (busy) return;
  busy = true;
  busyOp = Op;
  document.body.classList.add("waiting");
  // Work started from one dialog must not touch whichever dialog is open later.
  const origin = modal.open ? dialogSeq : 0;
  try {
    const answer = await call("action", { Op, ...params });
    onSent?.();
    await Promise.race([refresh(true), new Promise((done) => setTimeout(done, 2500))]);
    if (!keep && origin && modal.open && dialogSeq === origin) modal.close();
    if (msg) notice(msg);
    return answer;
  } catch (e) {
    if (!onError?.(e)) {
      if (modal.open && dialogSeq !== origin) notice(e.message, true);
      else warn(e.message);
    }
    return null;
  } finally {
    busy = false;
    busyOp = "";
    document.body.classList.remove("waiting");
    if (S) render();
  }
}
// A receipt follows one request until the host reports it in effect. Accepting
// the request is not success, and a silent host is not failure.
let receipt = null,
  lastKnown = null;
async function submit(Op, params, info) {
  if (busy) return notice("上一项操作还在处理，请稍候", true);
  const mine = { ...info, host: S.HostID, stage: "sending", started: mono(), after: Infinity };
  receipt = mine;
  if (modal.open) modal.close();
  renderReceipt();
  const sent = () => {
    mine.stage = "waiting";
    mine.after = pollSeq;
  };
  return action(
    Op,
    params,
    "",
    true,
    (e) => {
      if (e.unsure) {
        sent();
        mine.lost = true;
      } else {
        mine.stage = "failed";
        mine.detail = e.message;
      }
      return true;
    },
    sent,
  );
}
function settleReceipt() {
  const r = receipt;
  if (!r) return;
  if (r.host !== S.HostID) {
    receipt = null;
    return;
  }
  if (r.stage === "done") {
    if (mono() > r.until || linkState() !== "ok" || !r.done()) receipt = null;
    return;
  }
  if (r.stage !== "waiting" && r.stage !== "unsure") return;
  if (stateSeq > r.after && linkState() === "ok" && r.done()) {
    r.stage = "done";
    r.until = mono() + 5000;
  } else if (mono() - r.started > 110000) r.stage = "unsure";
}
function renderReceipt() {
  const el = $("#receipt");
  if (!el) return;
  const r = receipt;
  let text = "",
    kind = "",
    late = false;
  const pending = pendingTarget();
  const waiting = pending ? "等待 " + (named(pending)?.Name || "目标设备") + " 确认" : "";
  if (!r) {
    if (S.Online && switching() && linkState() === "ok") text = waiting || "主机正在调整线路，等待确认";
  } else if (r.stage === "sending") text = "正在提交：" + r.label;
  else if (r.stage === "waiting") {
    late = mono() - r.started > 30000;
    text = (waiting || r.label + "，等待状态生效") + (r.lost ? "。请求是否送达暂时未知" : "") + (late ? "。时间较长，仍在等待" : "");
  } else if (r.stage === "done") [text, kind] = [r.success, "good"];
  else if (r.stage === "failed") [text, kind] = ["没有完成：" + r.label + "。" + (r.detail || ""), "bad"];
  else [text, kind, late] = ["暂未确认：" + r.label + "。请以下方当前状态为准", "bad", true];
  el.hidden = !text;
  el.className = kind;
  setHTML(
    el,
    text
      ? `${icon(kind === "good" ? "check" : kind === "bad" ? "info" : "sync", 17)}<span role="status">${esc(text)}</span>${late ? btn("refresh", "刷新", "", "linkbtn") + '<button type="button" class="linkbtn" data-page="diagnose">诊断</button>' : ""}${r && ["done", "failed", "unsure"].includes(r.stage) ? `<button type="button" class="iconbtn" data-act="receipt-close" aria-label="关闭提示">${icon("close", 15)}</button>` : ""}`
      : "",
  );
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
// Host counters and shared exits are sampled by different clocks. Each keeps its
// own baseline. Arrival time only tells how long a source has been silent.
const GAP = 8000,
  KEEP = 302000,
  WINDOW = 60000;
let samples = [],
  exitSamples = [],
  latest = null,
  hostTrack = null,
  tracks = new Map(),
  scope = "",
  regime = "",
  regimeAt = 0,
  hostBreak = false,
  exitBreak = false,
  exitSet = "",
  hostBytesAt = 0;
function clearTelemetry() {
  samples = [];
  exitSamples = [];
  latest = hostTrack = hover = pin = null;
  tracks = new Map();
  scope = regime = exitSet = "";
  regimeAt = hostBytesAt = 0;
  hostBreak = exitBreak = false;
}
function collect(s) {
  const t = mono(),
    at = Date.now();
  const where = [s.HostID, !!s.Unified, !!s.SystemView].join("|");
  if (where !== scope) {
    clearTelemetry();
    scope = where;
  }
  const current = s.Mode + "|" + s.Target;
  if (current !== regime) {
    if (regime) exitBreak = true;
    regime = current;
    regimeAt = t;
  }
  if (!s.Online) {
    hostBreak = exitBreak = true;
    hostTrack = null;
    for (const k of tracks.values()) k.clock = null;
    latest = { t, at, rx: 0, tx: 0, byLane: {}, exit: null, n: 0, of: 0 };
    return;
  }
  const resumed = hostBreak;
  const system = s.ControlOnly || s.Unified,
    stamped = s.SampleMS > 0;
  let rx = latest?.rx ?? null,
    tx = latest?.tx ?? null;
  const h = hostTrack,
    waited = h ? t - h.at : 0;
  const dt = !h ? 0 : stamped && h.stamped ? s.SampleMS - h.clock : waited;
  const repeated = h && h.stamped === stamped && (stamped ? dt === 0 : dt < 550);
  if (!repeated) {
    const whole = h && h.stamped === stamped && dt > 0 && dt <= GAP && waited <= GAP && s.Rx >= h.rx && s.Tx >= h.tx;
    const instant = system && (!stamped || s.Mode === "off" || !h);
    if (h && !whole) hostBreak = true;
    rx = tx = null;
    if (whole ? instant : instant && !h && !resumed) rx = s.DownMbps ?? null;
    else if (whole) rx = ((s.Rx - h.rx) * 0.008) / dt;
    if (rx != null) tx = system ? (s.UpMbps ?? null) : ((s.Tx - h.tx) * 0.008) / dt;
    if (whole && s.Rx > h.rx) hostBytesAt = t;
    hostTrack = { clock: s.SampleMS, stamped, rx: s.Rx, tx: s.Tx, at: t };
    if (rx != null) {
      samples.push({ t, at, rx, tx: tx ?? 0, gap: hostBreak });
      hostBreak = false;
    }
  }
  const byLane = {};
  let touched = false;
  for (const k of tracks.values()) k.gone = true;
  for (const lane of s.Lanes || []) {
    const native = system && (!s.Unified || lane.ID.startsWith("system-"));
    const kind = !native && lane.ObservedMS > 0 ? "observed" : stamped ? "host" : "wall";
    const clock = kind === "observed" ? lane.ObservedMS : kind === "host" ? s.SampleMS : t;
    const counted = !native || (stamped && s.Mode === "pool");
    let k = tracks.get(lane.ID);
    const fresh = !k;
    if (fresh) tracks.set(lane.ID, (k = { born: t, segs: [], last: 0, rate: null }));
    k.gone = false;
    k.owner = lane.Owner;
    const same = !fresh && k.clock != null && k.kind === kind && k.counted === counted;
    const ms = same ? clock - k.clock : 0;
    if (same && (kind === "wall" ? ms < 550 : ms === 0)) {
      byLane[lane.ID] = k.rate;
      continue;
    }
    const whole = same && ms > 0 && ms <= GAP && t - k.at <= GAP && lane.Rx >= k.rx;
    let speed = null;
    if (!counted) speed = Math.max(0, lane.Mbps || 0);
    else if (whole) {
      const bytes = lane.Rx - k.rx;
      speed = (bytes * 0.008) / ms;
      k.segs.push({ to: t, ms, bytes });
      if (bytes > 0) k.last = t;
      touched = true;
    } else if (fresh && native && !resumed) speed = Math.max(0, lane.Mbps || 0);
    Object.assign(k, { kind, clock, counted, rx: lane.Rx, at: t, rate: speed, whole: counted && whole });
    byLane[lane.ID] = speed;
  }
  for (const [id, k] of tracks) {
    k.segs = k.segs.filter((g) => g.to > t - WINDOW);
    if (k.gone && !k.segs.length) tracks.delete(id);
  }
  let exit = latest?.exit ?? null,
    n = latest?.n ?? 0,
    of = latest?.of ?? 0;
  if (s.Mode !== "pool") exit = null;
  else if (touched) {
    const live = (s.Lanes || []).filter((l) => l.Available);
    const ready = live.filter((l) => tracks.get(l.ID).whole && laneFresh(l.ID, t));
    const set = ready.map((l) => l.ID).sort().join("|");
    exit = ready.reduce((sum, l) => sum + tracks.get(l.ID).rate, 0);
    n = ready.length;
    of = live.length;
    // Totals over different sets of exits are not one continuous curve.
    if (n) exitSamples.push({ t, at, v: exit, n, of, gap: exitBreak || (!!exitSet && set !== exitSet) });
    else exit = null;
    exitBreak = !n;
    exitSet = set;
  }
  latest = { t, at, rx, tx, byLane, exit, n, of };
  samples = samples.filter((v) => t - v.t <= KEEP);
  exitSamples = exitSamples.filter((v) => t - v.t <= KEEP);
}
function laneFresh(id, now = mono()) {
  const k = tracks.get(id);
  return !!k && !k.gone && k.clock != null && now - k.at <= GAP;
}
const hostFresh = (now = mono()) => !!hostTrack && now - hostTrack.at <= GAP;
const laneRate = (id) => (S.Online && linkState() !== "lost" && laneFresh(id) ? (tracks.get(id).rate ?? null) : null);
const exitNow = () => {
  const v = last(exitSamples);
  return S.Online && linkState() !== "lost" && S.Mode === "pool" && v && mono() - v.t <= GAP && latest?.exit != null ? v : null;
};
// Bytes received in one shared window, clipped where an interval crosses it.
function contribution(now = mono()) {
  const start = Math.max(now - WINDOW, regimeAt),
    live = new Set(available().map((l) => l.ID)),
    by = new Map();
  let total = 0,
    span = 0,
    worst = 0,
    moving = 0;
  for (const [id, k] of tracks) {
    if (!k.counted) continue;
    let bytes = 0,
      ms = 0;
    for (const g of k.segs) {
      const part = Math.min(1, (g.to - Math.max(g.to - g.ms, start)) / g.ms);
      if (part <= 0) continue;
      bytes += g.bytes * part;
      ms += g.ms * part;
    }
    total += bytes;
    by.set(k.owner, (by.get(k.owner) || 0) + bytes);
    span = Math.max(span, Math.min(ms, now - start));
    if (!k.gone && k.last && now - k.last <= 10000) moving++;
    if (live.has(id)) {
      const from = Math.max(start, k.born),
        until = now - k.at <= GAP ? k.at : now;
      if (until - from > 1000) worst = Math.max(worst, 1 - Math.min(1, ms / (until - from)));
    }
  }
  const usable = S.Mode === "pool" && S.Online && linkState() === "ok";
  const instantOnly = [...live].some((id) => tracks.get(id)?.counted === false);
  const ready = usable && !instantOnly && span >= 15000 && worst <= 0.5 && total > 0;
  const seconds = Math.round(span / 1000);
  const label = !usable
    ? S.Mode === "pool" ? "等待新的数据" : "当前模式不统计贡献"
    : instantOnly
      ? "部分出口仅提供瞬时速率，暂不显示占比"
    : span < 15000
      ? "正在收集数据"
      : worst > 0.5
        ? "数据不完整，暂不显示占比"
        : !total
          ? `近 ${seconds} 秒暂无传输`
          : `${worst > 0.2 ? "约 · " : ""}近 ${seconds} 秒接收字节占比`;
  return { total, by, moving, ready, complete: ready && worst <= 0.2, label, seconds, average: ready || (usable && !instantOnly && span >= 15000 && !total) ? (total * 0.008) / span : null };
}
function refresh(force = false) {
  if (inflight) return force ? inflight.then(() => refresh()) : inflight;
  inflight = poll().finally(() => (inflight = null));
  return inflight;
}
async function poll() {
  try {
    const requested = view;
    const seq = ++pollSeq;
    let s = await call("state");
    if (requested !== view) return;
    if (view === "auto") {
      if (!s.Unified && s.Profile !== "member" && s.HasSystem && !s.Enabled && s.Mode === "off" && !s.Download?.Running) s = await call("state", null, key, "system");
      if (requested !== view) return;
      view = s.SystemView ? "system" : "group";
    }
    collect(s);
    S = s;
    stateSeq = seq;
    seenAt = mono();
    failures = 0;
    if (invite && (invite.host !== S.HostID || S.InvitationActive === false ||
        (invite.expiry && S.InvitationUntilMS && S.InvitationUntilMS !== invite.expiry))) {
      clearInterval(startCountdown);
      forgetInvite();
      if (modal.open && dialogType === "qrDialog") {
        modal.close();
        if (busyOp !== "cancel-invite") notice("连接码已失效。需要添加设备时请重新生成。");
      }
    }
    if (lastKnown && lastKnown.host !== S.HostID) lastKnown = null;
    if (!S.Solo && routeState().active) lastKnown = { host: S.HostID, name: named(S.Target).Name };
    $("#boot").hidden = true;
    $("#shell").hidden = false;
    render();
    deliverCode();
    if (window.LinkFlowAndroid) checkOnOpen();
  } catch (e) {
    failures++;
    if (!S) $("#progress").textContent = e.message;
    else if (failures > 2) {
      if (failures === 3) render();
      if (Date.now() - lastError > 10000) {
        lastError = Date.now();
        notice(e.message, true);
      }
    }
    if (!(e instanceof TypeError) && e.message.includes("请重新打开")) clearInterval(loop);
    if (e instanceof TypeError || e instanceof ReferenceError || e instanceof SyntaxError) console.error(e);
  }
}
// Runs beside the poll, so a request that never returns still ages on screen.
function watchdog() {
  const now = mono();
  if (now - tickAt > 4000) awakeAt = now;
  tickAt = now;
  if (!S) return;
  const link = linkState();
  const sign = [link, link === "ok" ? "" : Math.floor(serviceAge() / 1000), hostFresh(now), lanes().map((l) => +laneFresh(l.ID, now)).join(""), receipt?.stage, receipt && now - receipt.started > 30000, receipt?.until < now].join("|");
  if (sign === lastSign) return;
  lastSign = sign;
  render();
}
function navigate(where, id = "") {
  if (!pages[where] || (where === "downloads" && S && !hasDownloads())) return;
  document.body.classList.remove("typing");
  if (page !== where || focusID !== id) body.innerHTML = "";
  page = where;
  focusID = id;
  activeTab = "detail";
  hover = pin = null;
  if (modal.open) modal.close();
  body.scrollTop = 0;
  render();
  body.focus({ preventScroll: true });
}
function render() {
  if (!S) return;
  settleReceipt();
  if (S.Solo) {
    renderStandalone();
    return;
  }
  if (page === "downloads" && !hasDownloads()) page = "overview";
  if (page === "device" && !devices().some((d) => d.ID === focusID)) {
    page = "overview";
    body.innerHTML = "";
  }
  pages.rules[1] = modeName("rules");
  const lit = sections[page] || page;
  setHTML(
    $("#nav"),
    ["overview", ...(hasDownloads() ? ["downloads"] : []), "diagnose", "settings"]
      .map(
        (k) =>
          `<button type="button" class="navitem ${lit === k ? "selected" : ""}" data-page="${k}" ${lit === k ? 'aria-current="page"' : ""}>${icon(pages[k][0], 20)}<span>${pages[k][1]}</span>${k === "downloads" && S.Download?.Running ? '<i class="dot up" title="正在下载"></i>' : k === "settings" && updateWaiting() ? '<i class="dot new" title="有新版本"></i>' : ""}</button>`,
      )
      .join(""),
  );
  $("#title").textContent = pages[page][1];
  const group = S.Unified && S.LocalHost ? "添加设备" : S.SystemView ? "设备组 · 系统加速" : "设备组";
  setHTML($("#link-group"), icon(S.Unified && S.LocalHost ? "plus" : "hub", 17) + "<span>" + group + "</span>");
  $("#link-group").setAttribute("aria-label", group);
  const route = routeState();
  setHTML($("#health"), badge(route.active && autoOn() ? "空闲互助" : route.label, route.active ? "" : route.warn ? "warn" : "neutral"));
  renderReceipt();
  renderPage();
  const warning = S.Issue || (!route.active && !route.off);
  setHTML(
    $("#status"),
    `<span class="safe ${warning ? "warning" : ""}">${icon(warning ? "info" : "shield", 15)}</span><span title="${esc(statusNote(route))}">${esc(statusNote(route))}</span><span class="spacer"></span><span>${esc(S.Name)} · ${role()}</span>${icon("time", 14)}<time>${elapsed(S.Started)}</time>`,
  );
}
function statusNote(route = routeState()) {
  const count = forNewConnections().length;
  return (
    S.Issue ||
    route.note ||
    S.Note ||
    (!classic() && S.Mode === "pool" && count === 1
      ? "仅 1 条可用出口，无法叠加带宽。"
      : `可用出口 ${count} / ${lanes().length}。${!systemLocal() && S.Backend === "manual" && S.Target === S.LocalID ? "使用本机代理的应用可接入。" : "新连接按当前模式分配。"}`)
  );
}
let loop, watch;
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
    awakeAt = tickAt = mono();
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) return;
      awakeAt = mono();
      refresh();
    });
    loop = setInterval(() => refresh(), 1100);
    watch = setInterval(watchdog, 1000);
    await refresh();
  } catch (e) {
    end(e.message);
  }
}
window.addEventListener("DOMContentLoaded", boot);
