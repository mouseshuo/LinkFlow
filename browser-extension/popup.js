import { domain } from "./policy.js";
import { version } from "./native.js";

const byId = id => document.getElementById(id);
const toggle = byId("enabled");
const input = byId("domain");
const status = byId("status");
let settings = { enabled: false, domains: [] };

function show(id, text) {
  byId(id).textContent = text || "";
  byId(id).hidden = !text;
}

async function refresh() {
  status.disabled = true;
  try {
    const value = await version();
    status.textContent = "本机已连接";
    status.title = "汇流 " + value + " · 点击重新检测";
    status.dataset.state = "online";
    show("notice");
  } catch {
    status.textContent = "重新检测";
    status.title = "重新检测本机连接";
    status.dataset.state = "offline";
    show("notice", "未连接到汇流。请先安装本机下载组件，再重新检测。");
  } finally {
    status.disabled = false;
  }
}

const messages = {
  running: "汇流正在下载，请稍候。",
  done: "汇流已保存并校验文件。",
  failed: "汇流未确认完成。请检查保存目录和本机连接。",
  invalid: "请使用支持的公开文件直链，如 ZIP 或 PDF。链接不能包含账号、密码或查询参数。",
  fallback: "已交回浏览器处理，请在下载列表中查看。",
  retry: "请在下载列表中检查原任务，必要时手动继续。",
  released: "原任务状态已改变。汇流仍可能保存文件。",
  unknown: "扩展已重启，请检查保存目录和浏览器下载列表。"
};

function render() {
  toggle.checked = settings.enabled;
  toggle.disabled = false;
  byId("editor").hidden = !settings.enabled;
  byId("empty").hidden = settings.domains.length > 0;
  const list = byId("list");
  list.replaceChildren();
  for (const host of settings.domains) {
    const row = document.createElement("li");
    const remove = document.createElement("button");
    remove.textContent = "移除";
    remove.setAttribute("aria-label", "移除 " + host);
    remove.onclick = () => save({ enabled: true, domains: settings.domains.filter(d => d !== host) });
    row.append(host, remove);
    list.append(row);
  }
}

async function save(next) {
  show("error");
  try {
    await chrome.storage.local.set({ settings: next });
    settings = next;
    input.value = "";
  } catch {
    show("error", "无法保存设置，请重新打开扩展。");
  }
  render();
}

toggle.onchange = async () => {
  toggle.disabled = true;
  const enabled = toggle.checked;
  try {
    if (enabled && !await chrome.permissions.request({ permissions: ["downloads"] })) {
      show("error", "未授予下载管理权限，仍可使用右键下载。");
      return;
    }
    await save({ ...settings, enabled });
  } catch {
    show("error", "无法更改下载权限，请检查浏览器设置。");
  } finally {
    render();
  }
};

document.querySelector("form").onsubmit = event => {
  event.preventDefault();
  const host = domain(input.value);
  if (!host) return show("error", "请输入完整域名，不含协议、路径、端口或通配符。");
  if (settings.domains.includes(host)) return show("error", "此域名已添加。");
  if (settings.enabled) save({ enabled: true, domains: [...settings.domains, host] });
};

status.onclick = refresh;
refresh();
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === "session" && changes.state) show("result", messages[changes.state.newValue]);
  if (area === "local" && changes.settings) {
    settings = changes.settings.newValue || { enabled: false, domains: [] };
    render();
  }
});
const { state } = await chrome.storage.session.get("state");
show("result", messages[state]);
const stored = await chrome.storage.local.get("settings");
if (stored.settings) settings = stored.settings;
if (settings.enabled && !await chrome.permissions.contains({ permissions: ["downloads"] })) {
  await save({ enabled: false, domains: [] });
}
render();
