"use strict";
function routeConfirmed(mode, target) {
  if (!S.Online || !target || S.Mode !== mode || S.Target !== target || S.Busy || S.Pending || autoOn()) return false;
  if (linkState() !== "ok" || (!classic() && S.Issue)) return false;
  return routeState().active || (!available().length && devices().some((d) => d.ID === target && d.Online));
}
function askMode(mode) {
  if (!can()) return;
  const auto = autoOn();
  if (mode === S.Mode && !(auto && mode !== "pool")) {
    if (mode === "rules") navigate("rules");
    else if (!classic() && !routeState().active && mode !== "off") notice(routeState().note);
    return;
  }
  const off = mode === "off";
  const apply = () => {
    if (!can()) return warn("主机正在忙，请稍后再试");
    const target = mode === "pool" ? S.Target : S.HostID;
    return submit("mode", { Mode: mode }, {
      label: off ? "恢复原网络" : "切换到" + modeName(mode),
      success: off ? "已恢复原网络，配对保留" : "已切换到" + modeName(mode),
      // An offline snapshot can also say off. Only a connected host confirms it.
      done: () => (off ? S.Online && S.Mode === "off" && !S.Busy && !S.Pending && (classic() || !S.Enabled) && !autoOn() : routeConfirmed(mode, target)),
    });
  };
  const notes = [auto ? "会同时退出空闲互助。" : "", downloadRisk()].filter(Boolean).join("");
  if (!off && mode !== "pool" && S.Target !== S.HostID && S.Mode === "pool") {
    confirmAction("将加速切回主机？", modeName(mode) + "在设备组的主机上运行。" + notes, "切换到主机", apply);
    return;
  }
  if (notes || (off && S.Target !== S.LocalID)) {
    confirmAction(off ? "恢复原网络？" : "切换到" + modeName(mode) + "？", (off ? "当前接收端会停止使用组内出口，配对保留。" : "") + notes, off ? "恢复原网络" : "确认切换", apply);
    return;
  }
  return apply();
}
function download(blob, name) {
  if (window.LinkFlowAndroid?.saveCSV && blob.type.startsWith("text/csv")) {
    blob.text().then((text) => window.LinkFlowAndroid.saveCSV(text));
    return;
  }
  const url = URL.createObjectURL(blob),
    anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = name;
  document.body.append(anchor);
  anchor.click();
  anchor.remove();
  setTimeout(() => URL.revokeObjectURL(url), 30000);
}
function selectBackend() {
  if (S.Enabled) {
    warn("请先恢复原网络再更改接入方式");
    return;
  }
  if (!canChangeBackend()) return warn("当前无法更改接入方式，请稍后再试");
  const descriptions = {
    manual: "在应用中手动设置 HTTP 或 SOCKS5 代理。不会修改系统设置。",
    clash: "选中设备时临时加载下载规则。需要 Clash Verge 运行在规则模式。",
    router: "为指定网桥的局域网客户端接入公网 TCP 流量。需 root 和 nftables。",
  };
  dialog(
    "接入方式",
    (S.Backends || ["manual"])
      .map((k) =>
        option(
          "do-backend",
          k === "router" ? "router" : "link",
          backendName(k) + (S.Backend === k ? " · 当前" : ""),
          descriptions[k],
          k,
        ),
      )
      .join(""),
  );
}
// Safe while another request is pending: these never change host state.
const passive = new Set(
  "close menu search theme themes theme-set unit period source tab device lane orphan more access about copyid copyproxy copy-link copy-extension copy-extension-path member-all member-kind receipt-close refresh update-cancel update-dismiss file-stop file-copy-hash show-invite".split(" "),
);
async function handleAction(op, v) {
  if (!S) return;
  if (op?.startsWith("update-")) return handleUpdate(op.slice(7), v);
  if (op?.startsWith("file-")) return fileAction(op, v);
  switch (op) {
    case "tool":
      if (v === "steam")
        return confirmAction("用实验参数启动 Steam？", "请先完全退出 Steam。汇流不会结束正在运行的进程。", "启动 Steam",
          () => action("tool", { Name: v }, "已请求启动 Steam"));
      return action("tool", { Name: v }, "已请求打开工具");
    case "apps":
      if (!can() || !(S.SystemView || systemLocal())) return;
      return dialog("编辑下载程序",
        hint("每行填写一个程序名，例如 chrome.exe。最多 32 个，保留内置名单。") +
        `<label class="field">自定义程序<textarea id="apps" maxlength="3600" spellcheck="false">${esc((S.Extra || []).join("\n"))}</textarea></label>` +
        hint("加速运行时保存将使当前连接短暂重连。"), foot("save-apps", S.Mode === "off" ? "保存" : "保存并重连"));
    case "save-apps":
      if (!can() || !(S.SystemView || systemLocal())) return warn("管理权限或主机状态已变化");
      return action("apps", { Extra: value("apps").split(/\r?\n/) }, "已发送至主机");
    case "browser-setup":
      dialog(
        "为浏览器准备汇流下载",
        hint("选择你使用的浏览器。汇流会在当前用户下注册本机下载组件并生成扩展目录，加载扩展的最后一步由你在浏览器中完成。") +
          ["edge", "chrome", "chromium"].map((which) =>
            cardRow(
              { edge: "Microsoft Edge", chrome: "Google Chrome", chromium: "Chromium" }[which],
              "仅当前电脑",
              btn("browser-install", "准备", "plus", "secondary", which) +
                btn("browser-remove", "撤销注册", "", "linkbtn", which),
            )
          ).join("") +
          hint("移动汇流程序后请重新注册。撤销注册后如需卸载，请在浏览器的扩展程序页移除汇流。"),
        btn("close", "关闭", "", "secondary"),
      );
      return;
    case "browser-install": {
      const answer = await action("browser-install", { Name: v }, "");
      if (!answer?.Value) return;
      const page = v === "edge" ? "edge://extensions" : "chrome://extensions";
      dialog(
        "本机组件已就绪",
        hint("1. 在当前浏览器打开扩展程序页，开启「开发者模式」。") +
          cardRow(page, "", btn("copy-extension", "复制地址", "copy", "tiny", page)) +
          hint("2. 点击「加载解压缩的扩展」，选择下方目录。") +
          formField("扩展目录", "extension-path", "", answer.Value, "text", 4096, "readonly") +
          hint("3. 打开工具栏中的汇流图标检测连接。保持汇流运行并切换到本机后，再右键公开下载链接。") +
          hint("已开始的单连接不会自动拆分。自动接管需要在扩展内单独授权。"),
        btn("copy-extension-path", "复制目录", "copy", "secondary") + btn("close", "完成", "", "primary"),
      );
      return;
    }
    case "copy-extension":
      return copyText(v);
    case "copy-extension-path":
      return copyText(value("extension-path"));
    case "browser-remove":
      return confirmAction("撤销本机注册？", "此浏览器将无法调用本机汇流组件。保留已下载文件和扩展目录。", "撤销注册", () =>
        action("browser-remove", { Name: v }, "本机注册已撤销")
      );
    case "start-chrome":
      if (!downloadReady()) return;
      return action("download-browser", {}, "已请求打开独立的 Chrome 下载窗口");
    case "ok-exit":
      await call("quit", {});
      end("多路下载已停止，可以关闭此窗口。");
      window.LinkFlowAndroid?.exit?.();
      window.close();
      return;
    case "ok":
      return confirmHandler?.();
    case "close":
      modal.close();
      return;
    case "search": {
      if (page !== "overview") navigate("overview");
      const node = $(".searchBox");
      node.hidden = !node.hidden;
      if (node.hidden) {
        memberText = $("#find").value = "";
        memberKind = "all";
      }
      render();
      if (!node.hidden) $("#find").focus();
      return;
    }
    case "member-all":
      memberAll = !memberAll;
      return renderPage();
    case "member-kind":
      memberKind = v;
      return renderPage();
    case "orphan":
      return navigate("diagnose");
    case "refresh":
      return refresh(true);
    case "receipt-close":
      receipt = null;
      return renderReceipt();
    case "manual":
      return selectList();
    case "assist-on":
      return startAssist();
    case "assist-off":
      return stopAssist();
    case "source":
      source = v === "host" ? "host" : "exits";
      store.put("source", source);
      pin = null;
      return renderPage();
    case "show-invite":
      return inviteLive() ? showInvite() : welcome();
    case "theme":
      return handleAction("theme-set", document.documentElement.dataset.theme === "dark" ? "light" : "dark");
    case "themes":
      dialog(
        "外观模式",
        [
          ["auto", "跟随系统"],
          ["light", "浅色"],
          ["dark", "深色"],
        ]
          .map(([k, label]) =>
            option(
              "theme-set",
              k === "dark" ? "moon" : k === "light" ? "sun" : "computer",
              label,
              k === theme ? "当前使用" : "应用到此设备",
              k,
            ),
          )
          .join(""),
      );
      return;
    case "theme-set":
      theme = v;
      store.put("theme", theme);
      applyTheme();
      modal.close();
      render();
      return;
    case "unit":
      unit = unit === "Mbps" ? "MB/s" : "Mbps";
      store.put("unit", unit);
      renderPage();
      return;
    case "period":
      period = period === 60 ? 300 : 60;
      store.put("period", period);
      renderPage();
      return;
    case "more":
      dialog(
        "更多操作 · " + role(),
        (can() ? option("check", "pulse", "检测线路", "检测已配对设备的响应") : "") +
        option("group", "hub", "设备组", "主机配对、扫码连接和设备管理") +
          option("themes", "sun", "外观模式", "跟随系统、浅色或深色") +
          option("access", "link", "接入指南", classic() ? "查看兼容模式说明" : "本机代理和网络配置") +
          option("export", "down", "导出运行记录", "保存当前会话的 CSV 文件") +
          option("update-check", "sync", "检查更新", "当前版本 " + (S.Version || "未知")) +
          option("about", "info", "关于汇流", "LinkFlow " + (S.Version || "")) +
          option("quit", "power", "退出汇流", classic() ? "关闭当前控制端" : "停止本机服务并释放临时配置"),
      );
      return;
    case "device":
      navigate("device", v);
      return;
    case "tab":
      activeTab = v;
      renderPage();
      return;
    case "pick":
      return selectList();
    case "choose":
      return selectTarget(v);
    case "mode":
      return askMode(v);
    case "check":
      return action("check", {}, "正在检测已配对的线路");
    case "lane": {
      const l = lanes().find((e) => e.ID === v);
      if (!l) return;
      const owner = named(l.Owner),
        tries = laneCounters(l),
        // Some older engines report a constant zero for bytes sent.
        sent = l.Tx > 0 || !l.ID.startsWith("system-") ? known(l.Tx, size) : "—";
      dialog(
        l.Name,
        cardRow("状态", l.Status || "未知") +
          laneDNSHint(l) +
          (S.Unified && !owner?.SystemDevice
            ? cardRow("共享出口连接", tries ? "尝试 " + tries.tries + " 次 · 建连失败 " + tries.fails + " 次 · 无响应 " + tries.silent + " 次" : "此出口不提供连接计数") +
              hint("共享开启后，符合条件的新下载连接才会分到这里。无法建连时尝试其他出口。请求发出后未收到回复，会让这条线路暂避该地址 25 秒。已有连接不会迁移。")
            : "") +
          cardRow("累计接收 / 发送", known(l.Rx, size) + " / " + sent) +
          cardRow("参考容量", "未测") +
          cardRow("活跃连接", l.Active == null ? "—" : l.Active + " 条") +
          cardRow("调度权重", known(l.Weight, (n) => Number(n).toFixed(2) + "×")),
        (owner ? btn("device", "查看设备", "computer", "secondary", owner.ID) : "") +
          btn("close", "完成", "", "primary"),
      );
      return;
    }
    case "policy":
      dialog(
        "选择调度算法",
        hint("决定新连接分到哪条出口，不影响由哪台设备接收。每条连接只走一个出口。更改只影响新连接，单条长连接无法同时使用多路带宽。") +
        option(
          "do-policy",
          "pulse",
          "自适应" + (S.Adaptive ? " · 当前" : ""),
          "优先使用空闲出口，再参考近期速度、活跃连接和接收网卡负载分配新连接。",
          "adaptive",
        ) +
          option(
            "do-policy",
            "switch",
            "轮询" + (!S.Adaptive ? " · 当前" : ""),
            "轮流使用每个可用出口。",
            "round",
          ),
      );
      return;
    case "do-policy":
      return action("policy", { Adaptive: v === "adaptive" });
    case "domains":
      if (!can() || classic() || S.Unified) return;
      dialog(
        "编辑域名名单",
        hint("每行一个域名，自动包含它的子域名。") +
          `<textarea id="rule-editor" rows="8" maxlength="48000" spellcheck="false" aria-label="域名名单" autofocus>${esc(S.Domains.join("\n"))}</textarea>`,
        foot("save-domains", "保存"),
      );
      return;
    case "save-domains":
      if (!can() || classic() || S.Unified) return warn("管理权限或主机状态已变化");
      return action("domains", { Domains: value("rule-editor").split(/\r?\n/) });
    case "group":
    case "pair":
      return welcome();
    case "switch-view":
      if (busy || !S.HasSystem) return;
      if (S.Download?.Running) return warn("请先等待当前下载完成或取消下载。");
      return changeGroupView();
    case "rebind-host": {
      const previous = S.Listen || S.SavedListen || "";
      const port = previous.split(":")[1] || "19467";
      const cards = suitableAddresses();
      const fallback = cards.length ? cards[0].Address + ":" + port : previous;
      dialog(
        "更换主机地址",
        formField("本机私网地址和端口", "bindAddress", "例如 192.168.0.20:19467", S.Listen || fallback, "text", 30, 'list="addresses"') +
          `<datalist id="addresses">${cards.map((x) => `<option value="${esc(x.Address)}:${esc(port)}">${esc(x.Name)}</option>`).join("")}</datalist>` +
          hint("请选择其他设备可达的本机网卡。原连接码将失效。已配对设备断线后会在局域网重新查找主机，跨网络可能需要重新扫码。"),
        foot("save-host-address", "应用地址"),
      );
      return;
    }
    case "save-host-address":
      if (await action("rebind-host", { Address: readAddress() }, "已更新主机地址")) {
        forgetInvite();
        welcome();
      }
      return;
    case "invite":
      return inviteForm();
    case "mobile-off":
      return confirmAction("关闭跨网入口？", "通过跨网码连接的设备将离线，配对记录会保留。", "关闭入口", async () => {
        if ((await action("mobile-pause", { Allow: false }, "已关闭跨网入口")) && invite?.mobile) forgetInvite();
      });
    case "mobile-on":
      return confirmAction("恢复跨网连接？", "主机将重新开放跨网端口，允许原有跨网成员重连。", "恢复连接", () => action("mobile-pause", { Allow: true }, "已请求恢复跨网连接"));
    case "mobile-invite":
      if (S.SystemView) {
        if (S.Download?.Running) return warn("请先完成或取消当前下载。");
        await changeGroupView();
        if (S.SystemView || !S.MobileSupported || S.MobilePaused) return;
      }
      return dialog("Wi-Fi / 5G 跨网扫码",
        hint("扫码后直接加入当前设备组。切换网络后自动重连，手机流量共享由手机自行开启。") +
        hint("主机将通过 Tailscale Funnel 开放独立的公网端口 8443。入组仍需一次性连接码。未配对的入口会随连接码失效而关闭，已配对后保留供重连。可在设备组中关闭。") +
        checkBox("manage-mobile", "允许切换加速对象", "仅为你信任的设备开启。"),
        foot("do-mobile", "开启并生成二维码", "grid"));
    case "do-mobile":
      return newLink("", checked("manage-mobile"), true);
    case "do-invite":
      return newLink(readAddress(), checked("manage-invite"));
    case "copy-link":
      return copyText(lastLink);
    case "revoke":
      if (await action("cancel-invite", {}, "连接码已撤销")) forgetInvite();
      return;
    case "join":
      return joinForm();
    case "paste-code":
      ++joinAttempt;
      $("#join-status").textContent = "";
      try {
        $("#invite-code").value = (await navigator.clipboard.readText()).trim();
      } catch {
        warn("请在连接码输入框中粘贴");
      }
      return;
    case "scan":
      ++joinAttempt;
      $("#join-status").textContent = "";
      if (window.LinkFlowAndroid) window.LinkFlowAndroid.scan();
      return;
    case "do-join":
      return joinGroup();
    case "closehub":
      if (await action("stop-sharing", {}, "已关闭配对监听")) forgetInvite();
      return;
    case "share": {
      if (S.Share) return action("share", { Share: false }, "已停止共享。经过本机的传输可能中断，配对保留");
      const phone = S.LocalID && local()?.Platform === "Android";
      return confirmAction(
        "允许其他设备使用本机网络？",
        "组内设备的下载会经过这台设备。" + (phone ? "使用移动数据时会消耗套餐流量，" : "使用按流量计费的网络时会产生费用，") + "转发给其他设备还会产生上传流量。校园网仍由这台设备自己登录。可随时关闭，配对保留。",
        "允许共享",
        () => action("share", { Share: true }, "已允许共享本机出口"),
      );
    }
    case "forget":
      return confirmAction(
        "从组内移除此设备？",
        "旧配对将失效，这台设备需要新的二维码才能再次加入。",
        "移除",
        async () => {
          if (await action("forget", { ID: v }, "已移除设备")) navigate("overview");
        },
        true,
      );
    case "leave":
      return confirmAction(
        "退出此设备组？",
        "将清除本机的组凭据并停止共享出口，其他设备仍可使用本组。",
        "退出设备组",
        async () => {
          if (await action("leave", {}, "已退出设备组")) navigate("overview");
        },
        true,
      );
    case "rename":
      dialog(
        "修改本机名称",
        formField("设备名称", "newName", "例如 工作电脑", S.Name, "text", 30, "autofocus"),
        foot("save-name", "保存"),
      );
      return;
    case "save-name":
      return action("name", { Name: value("newName").trim() });
    case "backend":
      return selectBackend();
    case "do-backend":
      if (!canChangeBackend()) return warn("当前无法更改接入方式，请稍后再试");
      return action("backend", { Backend: v });
    case "copyid":
      return copyText(v);
    case "copyproxy":
      return copyText(S.Proxy);
    case "interfaces": {
      const cards = S.Interfaces || [];
      dialog(
        "设置主机出口",
        hint("只选择有独立上行的网卡，最多四张。全部留空时使用系统默认出口。") +
          cards.map((c, i) => checkBox("net-" + i, c.Name, c.Address, S.Extra.includes(c.Address))).join(""),
        foot("save-interfaces", "保存"),
      );
      modal._cards = cards;
      return;
    }
    case "save-interfaces":
      return action("interfaces", {
        Extra: modal._cards.filter((_, i) => checked("net-" + i)).map((c) => c.Address),
      });
    case "router":
      dialog(
        "路由器管理入口",
        formField("管理地址", "routerUrl", "http://192.168.0.1/", S.RouterURL, "url", 255, "autofocus") +
          hint("仅接受局域网 IP 的 HTTP 或 HTTPS 地址。留空可移除入口。"),
        foot("save-router", "保存"),
      );
      return;
    case "save-router":
      return action("router", { RouterURL: value("routerUrl").trim() });
    case "access":
      return accessInfo();
    case "switch-info":
      return switchView();
    case "export": {
      const blob = await call("events.csv");
      download(blob, "LinkFlow-" + new Date().toISOString().slice(0, 10) + ".csv");
      if (modal.open) modal.close();
      return;
    }
    case "about":
      dialog(
        "关于汇流",
        `<div class="welcome"><img src="/logo.svg" alt="" width="44" height="44"><div><b>LinkFlow 汇流</b><small>v${esc(S.Version)} · MIT</small></div></div>` +
          hint("汇流在属于你的设备间调度网络连接。配对信息和运行记录由组内设备保存。") +
          hint("无需公网服务器，不上传设备列表。可选米家开关仅在显式配置后连接第三方服务。"),
        `<a class="secondary" href="https://github.com/mouseshuo/LinkFlow" target="_blank" rel="noopener noreferrer">项目主页 ${icon("external", 15)}</a>` +
          btn("close", "完成", "", "primary"),
      );
      return;
    case "quit":
      if (S.Download?.Running) return warn("请先完成或取消下载。");
      return confirmAction(
        "退出汇流？",
        classic()
          ? "只关闭当前控制台，不更改原主机的运行模式。"
          : "本机将断开当前设备组并停止本机代理。下次启动会自动重连。",
        "退出汇流",
        async () => {
          await call("quit", {});
          end("本机服务已停止，可以关闭此窗口。");
          window.LinkFlowAndroid?.exit?.();
          window.close();
        },
        true,
      );
  }
}
function bindActions() {
  document.addEventListener("click", (event) => {
    const el = event.target.closest("button[data-act],button[data-page]");
    if (!el || el.disabled) return;
    if (busy && !el.dataset.page && !passive.has(el.dataset.act)) return notice("上一项操作还在处理，请稍候", true);
    if (el.dataset.page) navigate(el.dataset.page);
    else Promise.resolve(handleAction(el.dataset.act, el.dataset.value || "")).catch((e) => warn(e.message));
  });
  document.addEventListener("input", (e) => {
    if (e.target.id === "invite-code" || e.target.id === "share-on-join") {
      ++joinAttempt;
      $("#join-status").textContent = "";
    }
    if (e.target.id === "find") {
      memberText = e.target.value;
      renderMembers();
    }
    if (["file-url", "file-name", "workers"].includes(e.target.id)) keepDraft();
    if (e.target.id === "event-filter") {
      eventText = e.target.value;
      renderEvents();
    }
  });
  document.addEventListener("change", (e) => {
    if (e.target.id === "filter-kind") {
      eventKind = e.target.value;
      renderEvents();
    }
  });
  document.addEventListener("keydown", (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.target.id === "plot" && plotKey(e)) return;
    if (e.key === "Escape" && !modal.open) {
      if ($(".searchBox")?.hidden === false) {
        handleAction("search");
        $("[data-act=search]")?.focus();
      }
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k" && !modal.open && S && !S.Solo) {
      e.preventDefault();
      if (page !== "overview") navigate("overview");
      if ($(".searchBox").hidden) handleAction("search");
      $("#find").focus();
      return;
    }
    if (e.key === "Enter" && modal.open && e.target.tagName === "INPUT" && !e.target.readOnly && !e.target.hasAttribute?.("readonly") && e.target.type !== "checkbox") {
      e.preventDefault();
      $(".dialog-foot .primary")?.click();
    }
  });
  // On a phone the keyboard should not push the navigation over the form.
  const viewport = window.visualViewport;
  let fullHeight = window.innerHeight || viewport?.height || 0;
  const clearTyping = () => document.body.classList.remove("typing");
  const typing = () => {
    const field = document.activeElement;
    const editable = !modal.open && /^(INPUT|TEXTAREA)$/.test(field?.tagName) && !field.readOnly && field.type !== "checkbox";
    const height = viewport?.height || window.innerHeight;
    if (!editable && height) fullHeight = height;
    document.body.classList.toggle("typing", !!(editable && height && (viewport?.scale || 1) === 1 &&
      Math.max(fullHeight, window.innerHeight || 0) - height > 100));
  };
  document.addEventListener("focusin", typing);
  document.addEventListener("focusout", clearTyping);
  viewport?.addEventListener?.("resize", typing);
  window.addEventListener("resize", typing);
  window.addEventListener("blur", clearTyping);
  document.addEventListener(
    "pointermove",
    (e) => {
      if (pin != null && e.target.closest("#plot")) pin = null;
      hover = e.target.closest("#plot") ? e.clientX : null;
      plotHover();
    },
    { passive: true },
  );
  document.addEventListener("pointerdown", (e) => {
    if (e.pointerType === "touch") {
      hover = e.target.closest("#plot") ? e.clientX : null;
      plotHover();
    }
  }, { passive: true });
  body.addEventListener(
    "scroll",
    () => {
      hover = null;
      plotHover();
    },
    { passive: true },
  );
  modal.addEventListener("close", () => {
    if (modal.open) return;
    clearTyping();
    clearInterval(startCountdown);
    modal.innerHTML = "";
    lastLink = "";
    const opener = modal._opener;
    modal._opener = null;
    if (opener) (opener.isConnected ? opener : body).focus({ preventScroll: true });
    confirmHandler = null;
    modal._cards = [];
    dialogType = "";
  });
  modal.addEventListener("click", (e) => {
    if (e.target === modal && !busy && !["qrDialog", "joinDialog"].includes(dialogType)) {
      const rect = modal.getBoundingClientRect();
      if (e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom)
        modal.close();
    }
  });
  window.linkFlowConnection = (code) => {
    pendingCode = String(code || "");
    deliverCode();
  };
  window.linkFlowNotice = (s) => notice(s);
  window.linkFlowBack = () => {
    clearTyping();
    if (modal.open) {
      modal.close();
      return true;
    }
    if ($(".searchBox")?.hidden === false) {
      handleAction("search");
      return true;
    }
    if (S?.Solo) return false;
    if (page !== "overview") {
      navigate(sections[page] || "overview");
      return true;
    }
    return false;
  };
}
// A scan can finish after Android rebuilt the page. Hold the code in memory
// until there is a place for it, and never connect without confirmation.
let pendingCode = "";
function deliverCode() {
  if (!pendingCode || !S) return;
  const code = pendingCode;
  pendingCode = "";
  if (!/^(?:lfc1\.[A-Za-z0-9_-]{72}|lfc2\.[A-Za-z0-9_-]{96,295})$/.test(code)) {
    warn("这不是有效的 LinkFlow 连接码");
    return;
  }
  if (!modal.open || dialogType !== "joinDialog") {
    if (modal.open) return notice("已识别连接码，请先完成当前操作再重新扫码", true);
    const free = !S.Solo && !S.Unified && !S.SystemView && !member() && !classic() && !(S.Listen || S.SavedListen) && devices().length <= 1 && !S.Bridge?.Enabled;
    if (!free && !S.Unified && !member() && !classic() && (S.Listen || S.SavedListen) && devices().length <= 1)
      return notice("请先在设备组中关闭监听，再扫码加入", true);
    if (!free) return notice("本机已有设备组，退出后才能加入其他组", true);
    joinForm();
  }
  $("#invite-code").value = code;
  ++joinAttempt;
  $("#form-error").textContent = "";
  notice(code.startsWith("lfc2.") ? "已识别 Wi-Fi / 5G 跨网码，请确认连接" : "已识别同一网络的连接码。使用 5G 请在主机生成跨网码");
}
