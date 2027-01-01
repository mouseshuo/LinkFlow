import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createHash, createPublicKey } from "node:crypto";
import { autoRequest, manualRequest, domain } from "../policy.js";
import { Transfers } from "../transfers.js";
import { sendNative, version } from "../native.js";

const url = "https://files.example.com/archive.zip";
const size = 8 * 1024 * 1024 + 1;
const settings = { enabled: true, domains: ["files.example.com"] };
const download = {
  id: 42, url, finalUrl: url, filename: "C:\\Downloads\\archive (1).zip",
  startTime: "2026-01-01T00:00:00.000Z", totalBytes: size, mime: "application/zip",
  danger: "safe", paused: false, canResume: false, state: "in_progress", incognito: false
};
const message = {
  op: "download", url, filename: "archive (1).zip", workers: 8, automatic: true, expectedBytes: size
};
const ok = { ok: true, bytes: size, name: message.filename, sha256: "af".repeat(32) };

test("MV3 identity, public key, permissions and bundled resources", () => {
  const load = file => readFileSync(new URL("../" + file, import.meta.url));
  const manifest = JSON.parse(load("manifest.json"));
  assert.equal(manifest.manifest_version, 3);
  assert.equal(manifest.incognito, "not_allowed");
  assert.deepEqual(manifest.permissions.sort(), ["alarms", "contextMenus", "nativeMessaging", "storage"]);
  assert.deepEqual(manifest.optional_permissions, ["downloads"]);
  assert.equal(manifest.host_permissions, undefined);
  assert.equal(manifest.content_scripts, undefined);
  const key = Buffer.from(manifest.key, "base64");
  assert.equal(createPublicKey({ key, format: "der", type: "spki" }).asymmetricKeyType, "rsa");
  const id = createHash("sha256").update(key).digest("hex").slice(0, 32)
    .replace(/./g, c => String.fromCharCode(97 + parseInt(c, 16)));
  assert.equal(id, "ippnlefkcakijpcebeemnajhoghnleeb");
  for (const [size, path] of Object.entries(manifest.icons)) {
    assert.equal(load(path).readUInt32BE(16), Number(size));
  }
  assert.ok(load(manifest.background.service_worker).length);
  assert.ok(load(manifest.action.default_popup).length);
});

test("one exact public domain, no patterns or literals", () => {
  assert.equal(domain("  FILES.EXAMPLE.com "), "files.example.com");
  for (const v of ["*", "*.example.com", "example.com:443", "https://example.com", "a.example.com/",
                   "localhost", "a.local", "a.localhost", "127.0.0.1", "0x7f.1", "[::1]",
                   "a..com", "a.com.", "a.com b.com", "a.com,b.com", "-abc.com", "example.com@a.com"]) {
    assert.equal(domain(v), null, v);
  }
});

test("right-click requests contain only the decoded basename and fragment-free URL", () => {
  assert.deepEqual(manualRequest("http://files.example.com/a%20b.pdf#page=4"),
    { op: "download", url: "http://files.example.com/a%20b.pdf", filename: "a b.pdf", workers: 8 });
  for (const raw of ["blob:" + url, "file:///a.zip", "https://user:pass@a.com/a.zip",
                     url + "?signature=secret", "http://127.0.0.1/a.zip", "https://a.com/a%2Fb.zip",
                     "https://a.com/a%5Cb.zip", "https://a.com/CON.zip", url + ".exe",
                     "https://a.com/a.exe.zip", "https://a.com/a%E2%80%AE.zip"]) {
    assert.equal(manualRequest(raw), null, raw);
  }
});

test("auto is opt-in and only handles confirmed safe direct downloads", () => {
  assert.deepEqual(autoRequest(download, settings), message);
  assert.deepEqual(autoRequest({ ...download, paused: true, canResume: true }, settings, true), message);
  for (const config of [undefined, {}, { ...settings, enabled: false }, { enabled: true, domains: ["example.com"] }]) {
    assert.equal(autoRequest(download, config), null);
  }
  for (const diff of [
    { totalBytes: size - 1 }, { totalBytes: -1 }, { totalBytes: Infinity }, { totalBytes: size + .1 },
    { danger: "accepted" }, { danger: "uncommon" }, { danger: undefined }, { state: "complete" },
    { paused: true }, { incognito: true }, { incognito: undefined }, { byExtensionId: "other" },
    { error: "USER_CANCELED" }, { mime: "application/x-msdownload" }, { mime: "text/html" },
    { mime: "" }, { filename: "setup.exe" }, { filename: "setup.cmd.zip" }, { filename: "setup.zip.lnk" },
    { filename: "setup.zip " }, { filename: "setup.pdf" }, { finalUrl: "" }, { finalUrl: url + "?s=1" }
  ]) assert.equal(autoRequest({ ...download, ...diff }, settings), null, JSON.stringify(diff));
  for (const raw of [url.replace("https", "http"), url.replace("files.", "a.files."), url + "?",
      url + "?token=abc", url + "#private", url.replace(".com", ".com:8080"), url + ".msi"]) {
    assert.equal(autoRequest({ ...download, url: raw, finalUrl: raw }, settings), null, raw);
  }
});

test("callback transport handles status, runtime.lastError, timeout and throws", async t => {
  const calls = [];
  globalThis.chrome = { runtime: {
    sendNativeMessage(host, msg, callback) {
      calls.push([host, msg]);
      callback({ ok: true, version: "1.0" });
    }
  } };
  t.after(() => { delete globalThis.chrome; });
  assert.equal(await version(), "1.0");
  assert.deepEqual(calls, [["io.github.mouseshuo.linkflow", { op: "status" }]]);
  chrome.runtime.lastError = { message: "host closed" };
  await assert.rejects(sendNative(message), /disconnected/);
  chrome.runtime.sendNativeMessage = () => {};
  await assert.rejects(sendNative(message, 5), /timeout/);
  chrome.runtime.sendNativeMessage = () => { throw new Error("missing"); };
  await assert.rejects(sendNative(message), /missing/);
});

function fixture() {
  const item = { ...download };
  const data = { settings: structuredClone(settings) };
  const events = [], states = [], alarms = new Set(), requests = [];
  const api = {
    storage: { local: {
      get: async key => structuredClone(key === null ? data : { [key]: data[key] }),
      set: async obj => { Object.assign(data, obj); },
      remove: async key => { delete data[key]; }
    } },
    alarms: {
      create: async name => { alarms.add(name); },
      clear: async name => alarms.delete(name)
    },
    downloads: {
      search: async ({ id }) => item.id === id ? [{ ...item }] : [],
      pause: async id => {
        assert.equal(id, item.id);
        assert.deepEqual(data["pause:42"], { id: item.id, startTime: item.startTime });
        assert.ok(alarms.has("pause:42"));
        events.push("pause");
        item.paused = item.canResume = true;
      },
      resume: async () => { events.push("resume"); item.paused = false; },
      cancel: async () => { events.push("cancel"); item.state = "interrupted"; }
    }
  };
  const controller = new Transfers(api, state => states.push(state), async msg => {
    requests.push(msg);
    events.push("native");
    return ok;
  }, async () => "1");
  return { controller, item, api, data, events, states, alarms, requests };
}

test("successful completion requires an acknowledged pause and a complete native receipt", async () => {
  const f = fixture();
  await Promise.all([f.controller.created(download), f.controller.created(download)]);
  await f.controller.created(download);
  assert.deepEqual(f.requests, [message]);
  assert.deepEqual(f.events, ["pause", "native", "cancel"]);
  assert.deepEqual(f.states, ["running", "done"]);
  assert.deepEqual(f.data, { settings });
  assert.equal(f.alarms.size, 0);
});

test("refused pauses, missing host and user-paused downloads never start native work", async () => {
  for (const kind of ["refused", "offline", "paused", "disabled", "no alarm"]) {
    const f = fixture();
    if (kind === "refused") f.api.downloads.pause = async () => { throw Error(); };
    if (kind === "offline") f.controller.check = async () => { throw Error(); };
    if (kind === "paused") f.item.paused = true;
    if (kind === "disabled") f.data.settings.enabled = false;
    if (kind === "no alarm") f.api.alarms.create = async () => { throw Error(); };
    await f.controller.created(download);
    assert.deepEqual(f.events, [], kind);
    assert.equal(f.data["pause:42"], undefined);
  }
});

test("pause is rechecked for resumability, size, identity and danger before native dispatch", async () => {
  for (const diff of [{ canResume: false }, { totalBytes: size + 1 }, { danger: "uncommon" },
    { filename: "different.zip" }, { mime: "application/octet-stream" }]) {
    const f = fixture();
    const pause = f.api.downloads.pause;
    f.api.downloads.pause = async id => { await pause(id); Object.assign(f.item, diff); };
    await f.controller.created(download);
    assert.deepEqual(f.events, ["pause", "resume"]);
  }
});

test("failure, disconnect, invalid receipts and mismatched bytes all resume the original", async () => {
  for (const response of [undefined, { ok: false }, { ...ok, sha256: "a" }, { ...ok, name: "../x.zip" },
    { ...ok, name: "archive.zip" }, { ...ok, name: "Archive (1).zip" }, { ...ok, name: "archive (1).pdf" },
    { ...ok, name: undefined }, { ...ok, bytes: String(size) }, { ...ok, sha256: "x".repeat(64) },
    { ...ok, bytes: size + 1 }, { ...ok, name: "abc.exe" }, "disconnect"]) {
    const f = fixture();
    f.controller.native = async () => {
      if (response === "disconnect") throw Error();
      return response;
    };
    await f.controller.created(download);
    assert.deepEqual(f.events, ["pause", "resume"], JSON.stringify(response));
    assert.equal(f.states.at(-1), "fallback");
    assert.deepEqual(f.data, { settings });
    assert.equal(f.alarms.size, 0);
  }
});

test("a compressed transfer length cannot authorize cancellation for the larger identity file", async () => {
  const f = fixture();
  const identityBytes = 20 * 1024 * 1024;
  f.controller.native = async request => {
    f.requests.push(request);
    return { ...ok, bytes: identityBytes };
  };
  await f.controller.created(download);
  assert.deepEqual(f.requests, [message]);
  assert.deepEqual(f.events, ["pause", "resume"]);
  assert.deepEqual(f.states, ["running", "fallback"]);
  assert.equal(f.item.paused, false);
});

test("late receipt cannot cancel a modified task, revoked domain or resumed download", async () => {
  for (const kind of ["changed", "revoked", "continued", "cancel failed"]) {
    const f = fixture();
    f.controller.native = async () => {
      if (kind === "changed") f.item.totalBytes++;
      if (kind === "revoked") f.data.settings.domains = [];
      if (kind === "continued") f.item.paused = false;
      if (kind === "cancel failed") f.api.downloads.cancel = async () => { throw Error(); };
      return ok;
    };
    await f.controller.created(download);
    assert.deepEqual(f.events, kind === "continued" ? ["pause"] : ["pause", "resume"]);
  }
});

test("user cancel, erase, resume and settings changes stop waiting even without a reply", async () => {
  for (const delta of [{ state: { current: "interrupted" } }, { erased: true }, { paused: { current: false } }, null]) {
    const f = fixture();
    f.controller.native = () => {
      if (delta) f.controller.changed({ id: 42, ...delta });
      else f.controller.update({ enabled: false });
      return new Promise(() => {});
    };
    await f.controller.created(download);
    assert.deepEqual(f.events, delta ? ["pause"] : ["pause", "resume"]);
    assert.equal(f.data["pause:42"], undefined);
  }
});

test("worker restart recovers only matching paused tasks and retries a failed resume", async () => {
  const f = fixture();
  const resume = f.api.downloads.resume;
  f.api.downloads.resume = async () => { throw Error(); };
  f.controller.native = async () => ({ ok: false });
  await f.controller.created(download);
  assert.equal(f.states.at(-1), "retry");
  assert.ok(f.alarms.has("pause:42"));
  assert.deepEqual(f.data["pause:42"], { id: 42, startTime: download.startTime });
  f.api.downloads.resume = resume;
  const fresh = new Transfers(f.api, () => {});
  await fresh.recover();
  await fresh.recover("pause:42");
  await fresh.created(download);
  assert.deepEqual(f.events, ["pause", "resume"]);
  assert.equal(f.alarms.size, 0);
  for (const diff of [{ startTime: "later" }, { state: "interrupted", error: "USER_CANCELED" },
    { paused: false }, { incognito: true }, { id: 43 }]) {
    Object.assign(f.item, download, { paused: true }, diff);
    f.data["pause:42"] = { id: 42, startTime: download.startTime };
    await fresh.recover();
    assert.equal(f.data["pause:42"], undefined);
  }
  assert.deepEqual(f.events, ["pause", "resume"]);
});

test("alarm and duplicate events leave an active handoff alone", async () => {
  const f = fixture();
  let started;
  const waiting = new Promise(resolve => { started = resolve; });
  let finish;
  f.controller.native = () => new Promise(resolve => {
    finish = resolve;
    started();
  });
  const running = f.controller.created(download);
  await waiting;
  await f.controller.recover("pause:42");
  await f.controller.created(download);
  assert.deepEqual(f.events, ["pause"]);
  assert.equal(f.item.paused, true);
  assert.ok(f.alarms.has("pause:42"));
  finish(ok);
  await running;
  assert.deepEqual(f.events, ["pause", "cancel"]);
  assert.equal(f.alarms.size, 0);
});

test("a delayed browser filename is read by ID and checked against the creation event", async () => {
  const f = fixture();
  let reads = 0;
  f.api.downloads.search = async ({ id }) => {
    assert.equal(id, download.id);
    return [++reads === 1 ? { ...download, filename: "" } : { ...f.item }];
  };
  await f.controller.created({ ...download, filename: "" });
  assert.deepEqual(f.events, ["pause", "native", "cancel"]);
  const g = fixture();
  g.item.startTime = "different";
  await g.controller.created(download);
  assert.deepEqual(g.events, []);
});
