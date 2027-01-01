import test from "node:test";
import assert from "node:assert/strict";
import { setImmediate } from "node:timers/promises";

function event() {
  const handlers = new Set();
  return {
    addListener(fn) { handlers.add(fn); },
    async emit(...args) {
      await Promise.all(Array.from(handlers, fn => fn(...args)));
      await setImmediate();
    }
  };
}

test("service worker registers manual actions and attaches download events after opt-in", async t => {
  const local = {}, session = {}, calls = [], menus = [];
  const area = store => ({
    get: async key => key === null ? { ...store } : { [key]: store[key] },
    set: async values => Object.assign(store, values),
    remove: async key => { delete store[key]; }
  });
  const response = { ok: true, name: "demo.pdf", bytes: 10_000_000, sha256: "0".repeat(64) };
  const api = globalThis.chrome = {
    runtime: {
      onInstalled: event(), onStartup: event(),
      sendNativeMessage(host, msg, callback) {
        calls.push(msg);
        callback(msg.op === "status" ? { ok: true, version: "test" } : response);
      }
    },
    contextMenus: { onClicked: event(), removeAll: cb => cb(), create: info => menus.push(info) },
    storage: { local: area(local), session: area(session), onChanged: event() },
    permissions: { onAdded: event(), onRemoved: event(), contains: async () => false },
    action: { setBadgeText: async () => {}, setBadgeBackgroundColor: async () => {} },
    alarms: { onAlarm: event(), create: async () => {}, clear: async () => true }
  };
  t.after(() => { delete globalThis.chrome; });
  await import("../background.js");
  await api.runtime.onInstalled.emit();
  assert.equal(menus.length, 1);
  assert.equal(menus[0].title, "用汇流多路下载");
  assert.deepEqual(menus[0].contexts, ["link"]);
  const url = "https://files.example.com/demo.pdf";
  const info = { menuItemId: menus[0].id, linkUrl: url };
  await api.contextMenus.onClicked.emit(info, { incognito: true });
  assert.equal(calls.length, 0);
  await api.contextMenus.onClicked.emit(info, { incognito: false });
  assert.deepEqual(calls, [{ op: "download", url, workers: 8, filename: "demo.pdf" }]);
  assert.deepEqual(session, { state: "done" });

  let cancelled = 0;
  const item = {
    id: 1, startTime: "2026-01-01T00:00:00Z", state: "in_progress", incognito: false,
    danger: "safe", paused: false, mime: "application/pdf", filename: "/downloads/demo.pdf",
    url, finalUrl: url, totalBytes: response.bytes
  };
  api.downloads = {
    onCreated: event(), onChanged: event(), onErased: event(),
    search: async ({ id }) => id === 1 ? [{ ...item }] : [],
    pause: async () => { item.paused = item.canResume = true; },
    cancel: async () => { cancelled++; }
  };
  await api.permissions.onAdded.emit({ permissions: ["downloads"] });
  await api.downloads.onCreated.emit({ ...item, id: 0 });
  assert.equal(calls.length, 1);
  local.settings = { enabled: true, domains: ["files.example.com"] };
  await api.storage.onChanged.emit({ settings: { newValue: local.settings } }, "local");
  await api.downloads.onCreated.emit({ ...item });
  assert.deepEqual(calls.slice(1), [
    { op: "status" }, { ...calls[0], automatic: true, expectedBytes: response.bytes }
  ]);
  assert.equal(cancelled, 1);
  assert.deepEqual(Object.keys(local), ["settings"]);
  await api.permissions.onRemoved.emit({ permissions: ["downloads"] });
  assert.deepEqual(local.settings, { enabled: false, domains: [] });
});
