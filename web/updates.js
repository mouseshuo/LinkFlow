"use strict";

let updateSession = 0, updatePhase = "";
const updateAPI = (op) => call("update/" + op, op === "status" ? null : {}, key, "group");

// Run after the first successful state refresh, even when the group is
// offline. A manual action owns the dialog and takes priority over this poll.
let checkRequested = true, checkingQuietly = false, nextCheck = 0, pendingNotice = null, retryOnce = true;
window.linkFlowResumed = () => { checkRequested = retryOnce = true; };
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) window.linkFlowResumed();
});
async function checkOnOpen() {
  if (document.hidden || !document.hasFocus() || busy || modal.open || checkingQuietly ||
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
  const { Phase: phase, Install: install } = s;
  updatePhase = phase;
  const loading = phase === "checking" || phase === "downloading";
  const labels = {
    checking: "检查中…",
    current: "已是最新版本 · " + s.Current,
    available: "发现新版本 " + s.Latest,
    downloading: "正在下载 " + s.Latest,
    ready: "下载完成，SHA-256 校验通过",
    error: s.Message,
    cancelled: "更新已取消",
  };
  const mark = loading ? "sync" : phase === "error" ? "info" : phase === "available" ? "down" : "check";
  const state = loading ? "pending" : phase === "error" ? "failed" : "success";
  let body = `<div role="status" class="release-state ${state}">${icon(mark, 18)}<span>${esc(labels[phase])}</span></div>`;
  let actions = loading ? btn("update-cancel", "取消") : btn("close", automatic ? "稍后提醒" : "关闭");
  if (phase === "available") {
    body += hint("当前版本 " + s.Current + "　·　" + s.File + "　·　" + size(s.Total));
    actions += btn("update-download", "下载更新", "down", "primary");
  } else if (phase === "downloading") {
    const pct = Math.floor(100 * s.Bytes / s.Total);
    body += `<progress aria-label="更新进度" value="${pct}" max="100"></progress>` +
      hint(size(s.Bytes) + " / " + size(s.Total) + "　·　" + pct + "%");
  } else if (phase === "ready") {
    const windows = install === "windows", android = install === "android";
    body += hint("LinkFlow " + s.Latest + "　·　" + (windows ? "安装将重启本机汇流，扫码组连接会短暂中断。" :
      android ? "请在系统安装界面确认升级，保留原有配对。" : "请在下载目录的 LinkFlow/updates 中解压 " + s.File + " 并替换旧版。"));
    actions += btn(android ? "update-apk" : "update-install",
      windows ? "安装并重启" : android ? "安装更新" : "打开下载目录", windows ? "sync" : android ? "down" : "folder", "primary", android ? s.SHA256 : "");
  } else if (phase === "error" || phase === "cancelled") {
    actions += btn("update-check", "重新检查", "sync", "primary");
  }
  if (phase === "downloading" && modal.querySelector("progress")) {
    modal.querySelector("progress").value = Math.floor(100 * s.Bytes / s.Total);
    modal.querySelector(".hint").textContent = size(s.Bytes) + " / " + size(s.Total) + "　·　" + modal.querySelector("progress").value + "%";
    return;
  }
  dialog("检查更新", body, actions, "release-dialog");
  $("#modal-title").insertAdjacentHTML("afterbegin", '<span class="release-icon">' + icon("sparkles", 20) + '</span>');
}

async function handleUpdate(op, value) {
  pendingNotice = null;
  checkRequested = false;
  if (op === "apk") {
    if (!window.LinkFlowAndroid?.installUpdate) return warn("请使用 Android 应用安装更新");
    window.LinkFlowAndroid.installUpdate(value);
    return;
  }
  const session = ++updateSession;
  if (op === "cancel") {
    updatePhase = "";
    modal.close();
    await updateAPI("cancel");
    return;
  }
  if (op === "check") drawUpdate({ Phase: "checking" });
  const active = () => session === updateSession && modal.open && dialogType === "release-dialog";
  try {
    let s = await updateAPI(op);
    while (active()) {
      if (s.Phase === "installing") {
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
modal.addEventListener("close", () => {
  if (modal.open || !updatePhase) return;
  ++updateSession;
  if (["checking", "downloading"].includes(updatePhase)) updateAPI("cancel").catch(() => {});
  updatePhase = "";
});
