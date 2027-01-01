import { completed, manualRequest } from "./policy.js";
import { sendNative } from "./native.js";
import { Transfers, recoveryAlarm } from "./transfers.js";

const menu = "linkflow-download";

function report(state) {
  // Never store URLs, paths, filenames, native errors or digests.
  chrome.storage.session.set({ state }).catch(() => {});
  const badge = { running: "…", done: "✓", failed: "!", retry: "!", invalid: "!" };
  chrome.action.setBadgeText({ text: badge[state] || "" }).catch(() => {});
  chrome.action.setBadgeBackgroundColor({ color: state === "done" ? "#087966" : "#5156DA" }).catch(() => {});
}

chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: menu, title: "用汇流多路下载", contexts: ["link"],
      targetUrlPatterns: ["https://*/*", "http://*/*"]
    });
  });
});

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  if (info.menuItemId !== menu || tab?.incognito) return;
  const request = manualRequest(info.linkUrl);
  if (!request) return report("invalid");
  report("running");
  try {
    report(completed(await sendNative(request), request) ? "done" : "failed");
  } catch {
    report("failed");
  }
});

const transfers = new Transfers(chrome, report);
let listening = false;

function listen() {
  if (listening || !chrome.downloads) return;
  chrome.downloads.onCreated.addListener(created);
  chrome.downloads.onChanged.addListener(changed);
  chrome.downloads.onErased.addListener(erased);
  listening = true;
}
function created(item) {
  ready.then(() => transfers.created(item)).catch(() => report("retry"));
}
function changed(delta) { transfers.changed(delta); }
function erased(id) { changed({ id, erased: true }); }

listen();
chrome.runtime.onStartup.addListener(() => { /* Wake the worker for recovery. */ });
chrome.permissions.onAdded.addListener(({ permissions }) => {
  if (permissions?.includes("downloads")) {
    listen();
    ready.then(() => transfers.recover()).catch(() => report("retry"));
  }
});
chrome.permissions.onRemoved.addListener(({ permissions }) => {
  if (permissions?.includes("downloads")) {
    listening = false;
    transfers.update(null);
    chrome.storage.local.set({ settings: { enabled: false, domains: [] } });
  }
});
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === "local" && changes.settings) transfers.update(changes.settings.newValue);
});
chrome.alarms.onAlarm.addListener(({ name }) => {
  if (recoveryAlarm(name)) ready.then(() => transfers.recover(name)).catch(() => report("retry"));
});

const ready = (async () => {
  if ((await chrome.storage.session.get("state")).state === "running") report("unknown");
  if (await chrome.permissions.contains({ permissions: ["downloads"] })) await transfers.recover();
})().catch(() => report("retry"));
