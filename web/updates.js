"use strict";

let updateSession = 0, updatePhase = "", updateInstall = "", updateLast = null, updateNotice = null;
const updateAPI = (op) => call("update/" + op, op === "status" ? null : {}, key, "group");

// Run after the first successful state refresh, even when the group is
// offline. A manual action owns the dialog and takes priority over this poll.
let checkRequested = true, checkingQuietly = false, nextCheck = 0, pendingNotice = null, retryOnce = true;
window.linkFlowResumed = () => { checkRequested = retryOnce = true; };
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) window.linkFlowResumed();
});
// An offer never takes the page away from typing, pairing, switching or a file.
function occupied() {
  const s = typeof S === "object" ? S : null;
  return busy || modal.open || !!(s?.Pending || s?.Busy || s?.Download?.Running || s?.Assist?.Phase === "switching") ||
    /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement?.tagName || "");
}
const updateWaiting = () => ["available", "ready"].includes((updateLast || pendingNotice)?.Phase);
function updateSummary() {
  const s = updateLast || pendingNotice;
  const now = "当前版本 " + (S.Version || "未知"), latest = s?.Latest || "新版本";
  return !s ? now : s.Phase === "available" ? now + "，可更新到 " + latest : s.Phase === "ready" ? latest + " 已下载，可以安装" :
    s.Phase === "downloading" ? "正在下载 " + latest + (s.Total > 0 ? " · " + Math.min(100, Math.floor(100 * (s.Bytes || 0) / s.Total)) + "%" : "") : now;
}
function renderUpdateNotice() {
  const el = $("#update-notice"), s = updateNotice;
  if (!el) return;
  el.hidden = !s;
  setHTML(el, s ? `${icon("sparkles", 17)}<span>${esc(s.Phase === "ready" ? (s.Latest || "新版本") + " 已下载，可以安装" : "发现新版本 " + (s.Latest || ""))}</span>${btn("update-check", "查看", "", "linkbtn")}${btn("update-dismiss", "稍后提醒", "", "linkbtn quiet")}` : "");
}
async function checkOnOpen() {
  if (document.hidden || !document.hasFocus() || occupied() || checkingQuietly ||
      !window.LinkFlowAndroid?.claimUpdateNotice) return;
  if (pendingNotice) {
    const s = pendingNotice;
    pendingNotice = null;
    if (window.LinkFlowAndroid.claimUpdateNotice(s.Latest)) drawUpdate(s, true);
    return;
  }
  if (!checkRequested || Date.now() < nextCheck) return;
  checkRequested = false;
  checkingQuietly = true;
  const session = updateSession;
  try {
    let s = await updateAPI("status");
    if (session !== updateSession || ["installing", "downloading"].includes(s.Phase)) return;
    if (!["ready", "checking"].includes(s.Phase)) s = await updateAPI("check");
    while (session === updateSession && s.Phase === "checking") {
      await new Promise(resolve => setTimeout(resolve, 600));
      if (session !== updateSession) return;
      s = await updateAPI("status");
    }
    if (session !== updateSession) return;
    if (["available", "ready"].includes(s.Phase) && s.Install === "android") pendingNotice = s;
    if (s.Phase === "error") {
      checkRequested = retryOnce;
      retryOnce = false;
    }
    nextCheck = Date.now() + (s.Phase === "error" ? 30000 : 300000);
  } catch {
    // Connectivity errors stay silent. Manual checks still show diagnostics.
    checkRequested = retryOnce;
    retryOnce = false;
    nextCheck = Date.now() + 30000;
  } finally {
    checkingQuietly = false;
  }
}

function drawUpdate(s, automatic = false) {
  updateLast = s;
  if (automatic) {
    updateNotice = s;
    return renderUpdateNotice();
  }
  const { Phase: phase, Install: install } = s;
  updatePhase = phase;
  updateInstall = install || updateInstall;
  const loading = phase === "checking" || phase === "downloading";
  const labels = {
    checking: "检查中…",
    current: "已是最新版本 · " + (s.Current || S?.Version || "未知"),
    available: "发现新版本 " + (s.Latest || ""),
    downloading: "正在下载 " + (s.Latest || "更新包"),
    ready: "下载完成，SHA-256 校验通过",
    error: s.Message,
    cancelled: "更新已取消",
    installing: "正在安装，汇流即将重启",
  };
  const pct = s.Total > 0 ? Math.min(100, Math.floor(100 * (s.Bytes || 0) / s.Total)) : null;
  const progress = pct == null ? size(s.Bytes) + "，总大小未知" : size(s.Bytes) + " / " + size(s.Total) + "　·　" + pct + "%";
  const mark = loading ? "sync" : phase === "error" ? "info" : phase === "available" ? "down" : "check";
  const state = loading ? "pending" : phase === "error" ? "failed" : "success";
  let body = `<div role="status" class="release-state ${state}">${icon(mark, 18)}<span>${esc(labels[phase] || s.Message || "更新状态未知")}</span></div>`;
  let actions = phase === "downloading" ? btn("update-cancel", "取消下载") + btn("close", "在后台继续") : loading ? btn("update-cancel", "取消") : btn("close", "关闭");
  if (phase === "available") {
    body += hint("当前版本 " + (s.Current || S?.Version || "未知") + "　·　" + (s.File || "更新包") + "　·　" + size(s.Total));
    actions += btn("update-download", "下载更新", "down", "primary");
  } else if (phase === "downloading") {
    body += `<progress aria-label="更新进度" ${pct == null ? "" : `value="${pct}"`} max="100"></progress>` +
      hint(progress) + (S?.Download?.Running ? hint("文件下载也在进行，两项下载会共用带宽。") : "");
  } else if (phase === "ready") {
    const windows = install === "windows", android = install === "android";
    body += hint("LinkFlow " + (s.Latest || "更新包") + "　·　" + (windows ? "安装将重启本机汇流，扫码组连接会短暂中断。" :
      android ? "请在系统安装界面确认升级，保留原有配对。" : "请在下载目录的 LinkFlow/updates 中解压 " + (s.File || "更新包") + " 并替换旧版。"));
    if ((windows || android) && S?.Download?.Running) body += hint("本机有文件正在下载，完成后才能安装更新。");
    if ((windows || android) && inviteLive()) body += hint("安装后，当前连接码需要重新生成。");
    if (windows && (S?.LocalHost || S?.LocalID === S?.HostID)) body += hint("本机是主机，组内设备会短暂断开。");
    actions += btn(android ? "update-apk" : "update-install",
      windows ? "安装并重启" : android ? "安装更新" : "打开下载目录", windows ? "sync" : android ? "down" : "folder", "primary", android ? s.SHA256 : "");
  } else if (phase === "error" || phase === "cancelled") {
    actions += btn("update-check", "重新检查", "sync", "primary");
  }
  if (phase === "downloading" && dialogType === "release-dialog" && modal.querySelector("progress")) {
    const bar = modal.querySelector("progress");
    if (pct == null) bar.removeAttribute("value");
    else bar.value = pct;
    modal.querySelector(".hint").textContent = progress;
    return;
  }
  dialog("检查更新", body, actions, "release-dialog");
  $("#modal-title").insertAdjacentHTML("afterbegin", '<span class="release-icon">' + icon("sparkles", 20) + '</span>');
}

// Installing restarts or replaces the app, so a running file always goes first.
// Opening the folder for a manual install interrupts nothing.
async function installAllowed() {
  await refresh(true);
  if (!S || linkState() !== "ok") {
    warn("暂时无法确认是否有文件正在下载，请稍后再试");
    return false;
  }
  if (!S.Download?.Running) return true;
  warn("有文件正在下载。请等它完成，或先到下载页取消，再安装更新。");
  return false;
}
async function handleUpdate(op, value) {
  if (op === "dismiss") {
    updateNotice = null;
    return renderUpdateNotice();
  }
  pendingNotice = null;
  updateNotice = null;
  checkRequested = false;
  renderUpdateNotice();
  if (op === "apk") {
    if (!window.LinkFlowAndroid?.installUpdate) return warn("请使用 Android 应用安装更新");
    if (!(await installAllowed())) return;
    window.LinkFlowAndroid.installUpdate(value);
    return;
  }
  if (op === "install" && updateInstall === "windows" && !(await installAllowed())) return;
  const session = ++updateSession;
  if (op === "cancel") {
    updatePhase = "";
    updateLast = null;
    if (modal.open && dialogType === "release-dialog") modal.close();
    await updateAPI("cancel");
    notice("已取消更新");
    return;
  }
  if (op === "check") drawUpdate({ Phase: "checking" });
  const active = () => session === updateSession && modal.open && dialogType === "release-dialog";
  try {
    // A download may still be running from an earlier visit. Look before asking.
    let s = op === "check" ? await updateAPI("status") : null;
    if (!["downloading", "ready", "checking", "installing"].includes(s?.Phase)) {
      if (op === "check" && !active()) return;
      s = await updateAPI(op);
    }
    while (active()) {
      if (s.Phase === "installing" && op === "install") {
        end("汇流正在重启，可以关闭此窗口。");
        window.close();
        return;
      }
      drawUpdate(s);
      if (!["checking", "downloading"].includes(s.Phase)) break;
      await new Promise(resolve => setTimeout(resolve, 420));
      if (!active()) return;
      s = await updateAPI("status");
    }
  } catch (e) {
    if (active()) drawUpdate({ Phase: "error", Message: e.message });
  }
}
// Closing the window only stops watching it. The service keeps downloading.
async function followUpdate() {
  const session = updateSession;
  while (session === updateSession) {
    await new Promise(resolve => setTimeout(resolve, 2500));
    if (session !== updateSession) return;
    let s;
    try {
      s = await updateAPI("status");
    } catch {
      continue;
    }
    if (session !== updateSession) return;
    updateLast = s;
    if (S && page === "settings") renderPage();
    if (s.Phase === "downloading") continue;
    if (s.Phase === "ready") {
      updateNotice = s;
      renderUpdateNotice();
    } else if (s.Phase === "error") notice("更新下载没有完成：" + (s.Message || "请稍后重试"), true);
    return;
  }
}
modal.addEventListener("close", () => {
  if (modal.open || !updatePhase) return;
  ++updateSession;
  const following = updatePhase === "downloading";
  updatePhase = "";
  if (following) followUpdate();
});
