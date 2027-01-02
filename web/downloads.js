"use strict";
function renderStandalone() {
  $("#shell").classList.add("standalone");
  if (!$("#down-title"))
    document.querySelector("header").innerHTML =
      `<img src="/logo.svg" width="33" height="33" alt=""><h1 id="down-title">LinkFlow</h1><span class="tag">多路下载</span><span class="spacer"></span>
 ${btn("file-folder", "下载目录", "folder", "secondary")}${btn("file-quit", "退出", "power", "textbtn")}`;
  renderDownloads();
  const foot = "下载使用当前系统网络。请先在汇流主机启用多路加速。";
  setHTML(
    $("#status"),
    `<span class="safe">${icon("shield")}</span><span>${foot}</span><span class="spacer"></span><time>v${esc(S.Version)}</time>`,
  );
}

// Keep the native listing local to the downloads page. The state poll must
// not rescan the directory or replace the buttons on every tick.
function renderCompleted(transfer) {
  const section = $("#file-library");
  if (!section) return;
  const stamp = JSON.stringify([transfer.Started, transfer.Running, transfer.SHA256]);
  if (section.stamp !== stamp) {
    section.stamp = stamp;
    let contents;
    try {
      const files = JSON.parse(window.LinkFlowAndroid.listDownloads());
      files.sort((a, b) => b.modified - a.modified || a.name.localeCompare(b.name));
      section.files = files;
      contents = files.length
        ? files
            .map(
              (file) => `<div class="option">
    <div><b><bdi>${esc(file.name)}</bdi></b><small>${size(file.size)} · ${esc(new Date(file.modified).toLocaleString())}</small></div>
    <div class="buttons">${btn("file-save", "导出", "down", "secondary", file.id)}${btn("file-delete", "删除", "trash", "danger", file.id)}</div>
   </div>`,
            )
            .join("")
        : empty("还没有已完成的文件", "folder");
    } catch {
      section.files = null;
      contents = empty("无法读取应用内的文件，请刷新重试");
    }
    setHTML(
      section,
      `<div class="cardtitle"><h3>已下载的文件</h3><span class="spacer"></span>${btn("file-refresh", "刷新", "history", "linkbtn")}</div>
   ${hint("文件保存在本机应用内。卸载应用或清除数据前，请先导出需要保留的文件。")}${contents}`,
    );
  }
  return section.files;
}
window.linkFlowDownloadsChanged = () => {
  const section = $("#file-library");
  if (!section) return;
  section.stamp = null;
  renderDownloads();
};
function downloadReady(route = routeState()) {
  return S.Solo || !!(route.active && S.Mode === "pool" && S.Target === S.LocalID && (S.SystemView || (!classic() && S.Enabled)));
}
function downloadRoute(route, ready) {
  const here = S.Mode === "pool" && S.Target === S.LocalID;
  const count = available().length;
  if (ready) {
    const text = count === 1 ? "仅 1 条可用出口，无法叠加带宽" : `当前有 ${count} 条可用出口，实际使用条数取决于文件和线路`;
    return badge("本机已加速") + `<span>${text}</span>`;
  }
  const waiting = !route.active && !route.off;
  const detail = waiting ? route.note : S.Manage ? "请先切到本机并启用多路加速。" : "请让主机将多路加速切到本机。";
  const self = local();
  const chooseSelf = here
    ? ""
    : btn("choose", "切到本机", "switch", "secondary", S.LocalID, can() && self?.Ready && self.Online ? "" : "disabled");
  return badge(waiting ? route.label : "本机未加速", route.warn ? "warn" : "neutral") +
    `<span>${esc(detail)}</span><span class="spacer"></span>${chooseSelf}`;
}
function canUseVerifiedIP(url) {
  if (S.Solo || classic() || S.Unified || !/^https:\/\/\S+$/i.test(url)) return false;
  try {
    return new window.URL(url).protocol === "https:";
  } catch {
    return false;
  }
}
function syncVerifiedIP() {
  const option = $("#file-verified-ip");
  if (!option) return;
  const allowed = canUseVerifiedIP(value("file-url").trim());
  if (!allowed) option.checked = false;
  option.disabled = !allowed || !!S.Download?.Running;
  setHTML($("#file-compat-state"), option.checked ? "本次已开启" : allowed ? "可选" : "仅限 HTTPS");
}
function exitContributions(t) {
  const entries = (t.ByExit || []).filter((v) => v.Bytes > 0);
  if (!entries.length) return "";
  const sum = entries.reduce((total, row) => total + row.Bytes, 0);
  const title = t.SystemTotals ? "下载期间的出口流量" : "文件分段来源";
  let note = t.SystemTotals
    ? "按系统下载计数器计算，可能包含同时进行的其他下载和协议开销。"
    : "按本文件各连接收到的响应正文统计，含重试。仅列出实际接收数据的出口。";
  if (entries.some((v) => v.VerifiedIP === true))
    note += "「已用兼容地址」表示该出口通过已验证的公网地址收到了本文件的数据。";
  return `<div class="byExit">
    <div class="cardtitle"><h3>${title}</h3><span class="spacer"></span><small>${entries.length} 路有流量</small></div>
    <div class="exitStack" aria-hidden="true">${entries.map((v, i) => `<i style="background:var(--c${i % 5});width:${(100 * v.Bytes) / sum}%"></i>`).join("")}</div>
    ${entries.map((v, i) => `<div class="exitShare"><i style="background:var(--c${i % 5})"></i>
      <div class="exitLabel"><span>${esc(v.Name)}</span>${v.VerifiedIP === true ? tag("已用兼容地址") : ""}</div>
      <b>${size(v.Bytes)}</b><small>${((100 * v.Bytes) / sum).toFixed(1)}%</small></div>`).join("")}
    ${hint(note)}
  </div>`;
}
function renderDownloads() {
  const transfer = S.Download || {};
  const full = !S.Solo && !classic();
  if (!$("#file-panel")) {
    body.innerHTML = `<div id="file-panel" class="wrap">
   <div class="dhero"><span class="modeIcon">${icon("down", 24)}</span><div><h2>多路下载</h2>
   <p>${S.Solo ? "一个文件并行分段，完成后自动合并。只需文件直链。" : "浏览器已有的单连接下载不会自动拆分。粘贴文件直链，汇流会在服务器支持时分段下载并合并。"}</p></div></div>
   <div id="file-device" class="routeInfo"></div>
   ${full && !window.LinkFlowAndroid ? `<section class="card options" id="browser-option">
    ${cardRow("Chrome 下载窗口", "在独立窗口中重新下载。Chrome 会尝试并行下载，实际并发数由浏览器和服务器决定。", btn("start-chrome", "打开 Chrome", "external"), "globe")}
    ${cardRow("Chrome / Edge 扩展", "右键公开文件直链，选「用汇流多路下载」。「自动加速大文件」默认关闭，可按域名开启。", btn("browser-setup", "设置扩展", "link"), "link")}
   </section>` : ""}
   ${(S.SystemView || systemLocal()) && S.Tools?.length ? `<section class="card options">${S.Tools.filter((id) => id !== "router").map((id) => {
     const [name, text] = {
       browser: ["下载浏览器", "在独立 Chrome 窗口尝试并行下载。"],
       edge: ["Edge 右键下载", "使用已配置扩展的浏览器。"],
       steam: ["Steam 下载 · 实验", "完全退出 Steam 后再启动。"],
       diagnostics: ["下载诊断", "查看 Steam 连接和各条线路的流量。"],
       guide: ["下载指南与实测", "在本机查看操作说明和实测记录。"],
     }[id];
     return cardRow(name, text, btn("tool", "打开", "external", "secondary", id), "down");
   }).join("")}</section>` : ""}
   <section class="card">
    <div class="cardtitle"><h3>新建下载</h3><span class="spacer"></span>${btn("file-paste", "粘贴链接", "copy", "linkbtn")}</div>
    <label class="field">文件直链<input id="file-url" placeholder="https://…" autocomplete="off" autocorrect="off" spellcheck="false" maxlength="8192" inputmode="url"></label>
    <div class="file-controls"><label class="field">保存名称<input id="file-name" autocomplete="off" placeholder="留空使用链接中的文件名" maxlength="160"></label>
     <label class="field">并发上限<select id="workers">${[1, 4, 8, 10, 12, 16].map((v) => `<option value="${v}" ${v === (S.Solo || S.SystemView || systemLocal() ? 10 : 8) ? "selected" : ""}>${v} 路</option>`).join("")}</select></label>
     ${btn("file-start", "开始下载", "down", "primary")}</div>
    <small class="hint">拖入链接也可添加。仅支持公开的 HTTP / HTTPS 文件，不读取浏览器登录信息。</small>
    ${full && !S.Unified ? `<div id="file-dns"></div>
    <details class="fileCompat"><summary>虚拟地址兼容 · <span id="file-compat-state"></span></summary>
     <label class="checkfield"><input type="checkbox" id="file-verified-ip" autocomplete="off" disabled>
      <span><b>仅为本次下载启用虚拟地址兼容</b>
      <small>只有当某个出口的 DNS 全部返回虚拟地址（198.18.0.0/15）时，汇流才会尝试其他连接已验证的公网地址。仅限同一 HTTPS 站点的同一文件，仍会核对证书，无须修改系统 DNS。</small></span>
     </label>
    </details>` : ""}
    <div id="file-error" role="alert"></div>
   </section>
   <section class="card" id="file-current"></section>
   ${window.LinkFlowAndroid?.listDownloads ? '<section class="card" id="file-library"></section>' : ""}
   <section class="card notes">
    <h3>哪些文件能走多路？</h3>
    ${hint("文件服务器需要支持字节范围请求，且提供可验证的文件版本。汇流会先检查这两项，条件不足时尝试单连接下载。")}
    ${hint("并发数控制同时请求的分段数量，实际使用的网络出口取决于当前组的线路和负载。不会覆盖已有文件，切换加速设备前建议先完成当前下载。")}
   </section></div>`;
    const input = $("#file-url");
    if (full && !S.Unified) {
      input.addEventListener("input", syncVerifiedIP);
      $("#file-verified-ip").addEventListener("change", syncVerifiedIP);
    }
    input.addEventListener("dragover", (e) => e.preventDefault());
    input.addEventListener("drop", (e) => {
      e.preventDefault();
      if (S.Download?.Running) return;
      const url = (e.dataTransfer.getData("text/uri-list") || e.dataTransfer.getData("text/plain"))
        .split("\n")[0]
        .trim();
      if (/^https?:\/\//i.test(url)) {
        input.value = url;
        syncVerifiedIP();
      }
    });
  }
  const route = routeState();
  const ready = downloadReady(route);
  $("#file-device").hidden = S.Solo;
  setHTML($("#file-device"), S.Solo ? "" : downloadRoute(route, ready));
  if (full && !S.Unified) {
    setHTML($("#file-dns"), recentDNS(lanes()));
    syncVerifiedIP();
  }
  const chrome = $("#browser-option [data-act=start-chrome]");
  if (chrome) chrome.disabled = !ready;
  $("#file-panel [data-act=file-start]").disabled = transfer.Running || !ready;
  for (const el of document.querySelectorAll("#file-url,#file-name,#workers,[data-act=file-paste]"))
    el.disabled = transfer.Running;
  const files = renderCompleted(transfer);
  const saved = transfer.SHA256 && files?.find((file) => file.name === transfer.Name);
  $("#file-current").hidden = !transfer.State || !!(files && transfer.SHA256 && !saved);
  if ($("#file-current").hidden) return;
  const t = transfer,
    pct = t.Total > 0 ? Math.min(100, (t.Received / t.Total) * 100) : 0;
  const speed = t.Running ? size(t.Rate) + "/s" : "";
  let controls = "";
  if (t.Running) controls = btn("file-stop", "取消下载", "close", "danger");
  else if (t.SHA256) {
    if (!t.Mobile) controls = btn("file-folder", "打开下载目录", "folder");
    else if (saved || !window.LinkFlowAndroid?.listDownloads)
      controls = btn("file-save", "导出文件", "down", "secondary", saved?.id);
  }
  setHTML(
    $("#file-current"),
    `<div class="cardtitle"><h3 class="fileTitle">${esc(t.Name)}</h3><span class="spacer"></span>${badge(t.State, t.State === "未完成" ? "warn" : t.Running || t.SHA256 ? "" : "neutral")}</div>
 <div class="progressBar"><i style="width:${t.Total > 0 ? pct : t.SHA256 ? 100 : 0}%"></i></div>
 <div class="tinyStats"><span>${size(t.Received)}${t.Total > 0 ? " / " + size(t.Total) : ""} ${t.Total > 0 ? "· " + pct.toFixed(1) + "%" : ""}</span><span>${speed}</span></div>
 ${hint(t.Message)}
 ${t.SHA256 ? `<div class="codeBox"><code>SHA-256　${esc(t.SHA256)}</code>${btn("file-copy-hash", "复制", "copy")}</div>` : ""}
 <div class="buttons">${controls}</div>${exitContributions(t)}`,
  );
}
async function fileAction(op, id) {
  const error = $("#file-error");
  if (error) error.textContent = "";
  try {
    switch (op) {
      case "file-paste": {
        const input = $("#file-url");
        try {
          const android = window.LinkFlowAndroid;
          const link = android?.pasteDownloadLink
            ? android.pasteDownloadLink()
            : (await navigator.clipboard.readText()).trim();
          if (!link || link.length > 8192 || !/^https?:\/\/\S+$/i.test(link)) throw Error();
          input.value = link;
          syncVerifiedIP();
        } catch {
          input.focus();
          throw Error("请在输入框中粘贴完整的 HTTP 或 HTTPS 文件直链");
        }
        return;
      }
      case "file-start": {
        if (S.Download?.Running || !downloadReady()) return;
        const input = $("#file-url");
        const URL = input.value.trim();
        if (!/^https?:\/\//i.test(URL)) throw Error("请先粘贴公开文件的 HTTP 或 HTTPS 直链");
        const Name = value("file-name").trim();
        if (window.LinkFlowAndroid?.listDownloads) {
          let name = Name;
          if (!name)
            try {
              name = decodeURIComponent(new window.URL(URL).pathname).split("/").filter(Boolean).pop();
            } catch {}
          if (/\.part$/i.test(name)) throw Error("请填写不以 .part 结尾的保存名称，以便完成后导出");
        }
        const request = { URL, Name, Workers: Number(value("workers")) };
        const option = $("#file-verified-ip");
        if (option?.checked && canUseVerifiedIP(URL)) request.UseVerifiedIP = true;
        await call("download", request);
        if (option) option.checked = false;
        if (input === $("#file-url")) {
          input.value = "";
          $("#file-name").value = "";
          syncVerifiedIP();
        }
        await refresh(true);
        return;
      }
      case "file-stop":
        await call("cancel-download", {});
        return refresh(true);
      case "file-folder":
        await call("folder", {});
        return;
      case "file-copy-hash":
        return copyText(S.Download.SHA256);
      case "file-refresh":
        return window.linkFlowDownloadsChanged();
      case "file-delete":
        window.LinkFlowAndroid.deleteDownload(id);
        return;
      case "file-save":
        if (!window.LinkFlowAndroid?.saveFile) throw Error("请升级到支持导出的 Android 客户端");
        window.LinkFlowAndroid.saveFile(window.LinkFlowAndroid.listDownloads ? id : S.Download.Name);
        return;
      case "file-quit":
        if (S.Download?.Running)
          return confirmAction(
            "停止下载并退出？",
            "未完成的文件会被移除。",
            "停止并退出",
            () => handleAction("ok-exit"),
            true,
          );
        return handleAction("ok-exit");
    }
  } catch (e) {
    if (error) error.textContent = e.message;
    else warn(e.message);
  }
}
