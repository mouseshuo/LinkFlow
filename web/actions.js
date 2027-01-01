"use strict";
function askMode(mode) {
  if (!can()) return;
  if (mode === S.Mode) {
    if (mode === "rules") navigate("rules");
    else if (!classic() && !routeState().active && mode !== "off") notice(routeState().note);
    return;
  }
  const apply = () =>
    action("mode", { Mode: mode }, mode === "off" ? "已请求恢复原网络" : "正在切换到" + modeName(mode));
  if (mode !== "pool" && mode !== "off" && S.Target !== S.HostID && S.Mode === "pool") {
    confirmAction("将加速切回主机？", modeName(mode) + "在设备组的主机上运行。", "切换到主机", apply);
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
async function handleAction(op, v) {
  if (!S) return;
  if (op?.startsWith("file-")) return fileAction(op, v);
  switch (op) {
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
    case "menu":
      document.body.classList.toggle("menuopen");
      return;
    case "search": {
      const node = $(".searchBox");
      node.hidden = !node.hidden;
      if (!node.hidden) $("#find").focus();
      else {
        $("#find").value = "";
        renderMembers();
      }
      return;
    }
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
        "更多操作",
        option("account", "hub", "LinkFlow 账号", S.AccountName || "登录、建组或分发账号") +
          option("access", "link", "接入指南", classic() ? "查看兼容模式说明" : "本机代理和网络配置") +
          option("export", "down", "导出运行记录", "保存当前会话的 CSV 文件") +
          option("about", "info", "关于汇流", "LinkFlow " + S.Version) +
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
      const owner = devices().find((d) => d.ID === l.Owner);
      dialog(
        l.Name,
        cardRow("状态", l.Status) +
          laneDNSHint(l) +
          cardRow("累计接收 / 发送", size(l.Rx) + " / " + size(l.Tx)) +
          cardRow("活跃连接", l.Active + " 条") +
          cardRow("调度权重", Number(l.Weight || 0).toFixed(2) + "×"),
        (owner ? btn("device", "查看设备", "computer", "secondary", owner.ID) : "") +
          btn("close", "完成", "", "primary"),
      );
      return;
    }
    case "policy":
      dialog(
        "选择调度策略",
        option(
          "do-policy",
          "pulse",
          "自适应" + (S.Adaptive ? " · 当前" : ""),
          "按近期速度与负载分配新连接。",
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
      dialog(
        "编辑域名名单",
        hint("每行一个域名，自动包含它的子域名。") +
          `<textarea id="rule-editor" rows="8" maxlength="48000" spellcheck="false" aria-label="域名名单" autofocus>${esc(S.Domains.join("\n"))}</textarea>`,
        foot("save-domains", "保存"),
      );
      return;
    case "save-domains":
      return action("domains", { Domains: value("rule-editor").split(/\r?\n/) });
    case "account":
      return welcome();
    case "pair":
      return S.AccountName && S.LocalHost ? newLink() : welcome();
    case "create":
      return accountForm(true);
    case "login":
      return accountForm(false);
    case "paste-login":
      return pasteLogin();
    case "showpass": {
      const el = $("#pass");
      el.type = el.type === "password" ? "text" : "password";
      modal.querySelector("[data-act=showpass]").textContent = el.type === "password" ? "显示密码" : "隐藏密码";
      return;
    }
    case "do-create": {
      const address = readAddress();
      const r = await action(
        "account-create",
        { Account: value("accountName").trim(), Password: value("pass"), Address: address },
        "",
        true,
      );
      if (r) {
        modal.close();
        await newLink(address, true);
      }
      return;
    }
    case "do-login": {
      const r = await action(
        "login",
        {
          Account: value("accountName").trim(),
          Password: value("pass"),
          Address: value("hostAddress").trim(),
          Share: checked("share-on-join"),
        },
        "登录成功，正在同步设备",
      );
      if (r) navigate("overview");
      else if ($("#hostDetails")) $("#hostDetails").open = true;
      return;
    }
    case "issue":
      return issueForm();
    case "do-issue": {
      const list = await call("issue", { Prefix: value("prefix"), Count: Number(value("amount")) });
      handouts = list;
      return showIssued();
    }
    case "copy-one": {
      const e = handouts[Number(v)];
      if (!e) return;
      if ((await copyText(handout(e))) !== false && $("#given-" + v))
        $("#given-" + v).textContent = "已复制此账号";
      return;
    }
    case "copy-account":
      return copyText(S.AccountName);
    case "rebind-host": {
      const previous = S.Listen || S.SavedListen || "";
      const port = previous.split(":")[1] || "19467";
      const cards = suitableAddresses();
      const fallback = cards.length ? cards[0].Address + ":" + port : previous;
      dialog(
        "更换主机地址",
        formField("本机私网地址和端口", "bindAddress", "例如 192.168.0.20:19467", S.Listen || fallback, "text", 30, 'list="addresses"') +
          `<datalist id="addresses">${cards.map((x) => `<option value="${esc(x.Address)}:${esc(port)}">${esc(x.Name)}</option>`).join("")}</datalist>` +
          hint("请选择其他设备可达的本机网卡。原连接码将失效。账号成员断线后会尝试在局域网重新发现主机，跨网和独立配对设备可能需要重新登录或扫码。"),
        foot("save-host-address", "应用地址"),
      );
      return;
    }
    case "save-host-address":
      if (await action("rebind-host", { Address: readAddress() }, "已更新主机地址")) welcome();
      return;
    case "password":
      dialog(
        "修改组密码",
        hint("修改后，" + accountRemoval) +
          formField("当前密码", "current", "", "", "password") +
          formField("新密码", "pass", "至少 10 个字符", "", "password"),
        foot("save-pass", "修改并退出旧会话"),
      );
      return;
    case "save-pass":
      return action("password", { CurrentPassword: value("current"), Password: value("pass") }, "密码已修改");
    case "close-account":
      dialog(
        "关闭账号登录",
        hint("关闭后将删除本账号的登录凭据。" + accountRemoval) +
          formField("输入组密码确认", "current", "", "", "password"),
        cancel() + btn("do-close-account", "关闭账号", "", "danger solid"),
      );
      return;
    case "do-close-account":
      return action("account-close", { CurrentPassword: value("current") }, "本组账号已关闭");
    case "connect":
      return newLink();
    case "invite":
      return inviteForm();
    case "do-invite":
      return newLink(readAddress(), checked("manage-invite"));
    case "copy-link":
      return copyText(lastLink);
    case "revoke":
      return action("cancel-invite", {}, "连接码已撤销");
    case "join":
      return joinForm();
    case "paste-code":
      try {
        $("#invite-code").value = (await navigator.clipboard.readText()).trim();
      } catch {
        warn("请在连接码输入框中粘贴");
      }
      return;
    case "scan":
      if (window.LinkFlowAndroid) window.LinkFlowAndroid.scan();
      return;
    case "do-join": {
      const r = await action(
        "join",
        { Invite: value("invite-code").trim(), Share: checked("share-on-join") },
        "已连接，正在同步设备",
      );
      if (r) navigate("overview");
      return;
    }
    case "closehub":
      return action("stop-sharing", {}, "已关闭配对监听");
    case "share": {
      const next = !S.Share;
      if (next)
        return confirmAction(
          "共享本机出口？",
          "组内选中的设备将可使用本机网络。校园网仍由这台设备自己登录。",
          "允许共享",
          () => action("share", { Share: true }, "已允许共享本机出口"),
        );
      return action("share", { Share: false }, "已停止分配本机出口");
    }
    case "forget":
      return confirmAction(
        "从组内移除此设备？",
        "设备将断开连接。知道当前账号密码的设备可以重新登录，需要彻底退出时请同时修改组密码。",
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
          hint("汇流在属于你的设备间调度网络连接。每个独立组的账号、配对和运行记录由组内设备保存。") +
          hint("无需公共账号服务器，不收集校园网密码，不上传设备列表。可选米家开关仅在显式配置后连接第三方服务。"),
        `<a class="secondary" href="https://github.com/mouseshuo/LinkFlow" target="_blank" rel="noopener noreferrer">项目主页 ${icon("external", 15)}</a>` +
          btn("close", "完成", "", "primary"),
      );
      return;
    case "quit":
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
    if (!el || el.disabled || busy) return;
    if (el.dataset.page) navigate(el.dataset.page);
    else handleAction(el.dataset.act, el.dataset.value || "").catch((e) => warn(e.message));
  });
  document.addEventListener("input", (e) => {
    if (e.target.id === "find") renderMembers();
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
    if (e.key === "Escape" && !modal.open) {
      document.body.classList.remove("menuopen");
      if (!$(".searchBox").hidden) handleAction("search");
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k" && !modal.open) {
      e.preventDefault();
      if ($(".searchBox").hidden) handleAction("search");
      $("#find").focus();
      return;
    }
    if (e.key === "Enter" && modal.open && e.target.tagName === "INPUT" && e.target.type !== "checkbox") {
      e.preventDefault();
      $(".dialog-foot .primary")?.click();
    }
  });
  document.addEventListener(
    "pointermove",
    (e) => {
      hover = e.target.closest("#plot") ? e.clientX : null;
      plotHover();
    },
    { passive: true },
  );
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
    clearInterval(startCountdown);
    modal.innerHTML = "";
    handouts = [];
    lastLink = "";
    confirmHandler = null;
    modal._cards = [];
    dialogType = "";
  });
  modal.addEventListener("click", (e) => {
    if (e.target === modal && !busy) {
      const rect = modal.getBoundingClientRect();
      if (e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom)
        modal.close();
    }
  });
  window.linkFlowConnection = (code) => {
    if (!modal.open || dialogType !== "joinDialog") return;
    if (!/^lfc1\.[A-Za-z0-9_-]{72}$/.test(code)) {
      warn("这不是有效的 LinkFlow 连接码");
      return;
    }
    $("#invite-code").value = code;
    notice("已识别，请确认连接");
  };
  window.linkFlowNotice = (s) => notice(s);
  window.linkFlowBack = () => {
    if (modal.open) {
      modal.close();
      return true;
    }
    if (document.body.classList.contains("menuopen")) {
      document.body.classList.remove("menuopen");
      return true;
    }
    if (page !== "overview") {
      navigate("overview");
      return true;
    }
    return false;
  };
}
