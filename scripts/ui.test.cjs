// Runs the real index.html and every script against a tiny DOM, a fake clock and
// a fake local service. It checks behaviour and markup, never pixels.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const web = (name) => fs.readFileSync(path.join(__dirname, "../web", name), "utf8").replace(/^\uFEFF/, "");
const index = web("index.html");
const scripts = [...index.matchAll(/<script src="\/([^"]+)"/g)].map((m) => m[1]);

// ---- DOM -------------------------------------------------------------------
const VOID = new Set("input img br meta link hr".split(" "));
const decode = (s) => s.replace(/&(lt|gt|quot|#39|amp);/g, (_, k) => ({ lt: "<", gt: ">", quot: '"', "#39": "'", amp: "&" })[k]);
class Node {
  constructor(type, value = "") {
    this.nodeType = type;
    this.nodeValue = value;
    this.parentNode = null;
    this.childNodes = [];
  }
  get firstChild() { return this.childNodes[0] || null; }
  get nextSibling() {
    const all = this.parentNode?.childNodes;
    return all?.[all.indexOf(this) + 1] || null;
  }
  get textContent() { return this.nodeType === 3 ? this.nodeValue : this.childNodes.map((n) => n.textContent).join(""); }
  set textContent(v) {
    for (const n of this.childNodes) n.parentNode = null;
    this.childNodes = [];
    if (v !== "") this.insertBefore(new Node(3, String(v)), null);
  }
  insertBefore(node, ref) {
    node.remove();
    node.parentNode = this;
    const at = ref ? this.childNodes.indexOf(ref) : this.childNodes.length;
    assert.ok(at >= 0, "insertBefore needs a child");
    this.childNodes.splice(at, 0, node);
  }
  append(...nodes) { nodes.forEach((n) => this.insertBefore(n, null)); }
  remove() {
    const all = this.parentNode?.childNodes;
    if (all) all.splice(all.indexOf(this), 1);
    this.parentNode = null;
  }
  contains(n) {
    while (n && n !== this) n = n.parentNode;
    return !!n;
  }
}
const camel = (s) => s.replace(/-(.)/g, (_, c) => c.toUpperCase());
const dashed = (s) => s.replace(/[A-Z]/g, (c) => "-" + c.toLowerCase());
class Element extends Node {
  constructor(tag, doc) {
    super(1);
    Object.assign(this, { tagName: tag.toUpperCase(), doc, map: new Map(), style: {}, listeners: {}, scrollTop: 0, clientWidth: 600, clientHeight: 200, offsetWidth: 90 });
    this.dataset = new Proxy({}, { get: (_, k) => this.map.get("data-" + dashed(String(k))), set: (_, k, v) => (this.map.set("data-" + dashed(k), String(v)), true) });
    const set = () => new Set((this.map.get("class") || "").split(/\s+/).filter(Boolean));
    const save = (s) => this.map.set("class", [...s].join(" "));
    this.classList = {
      contains: (c) => set().has(c),
      add: (c) => save(set().add(c)),
      remove: (c) => { const s = set(); s.delete(c); save(s); },
      toggle: (c, on = !set().has(c)) => (on ? this.classList.add(c) : this.classList.remove(c)),
    };
    if (tag === "template") this.content = new Element("fragment", doc);
  }
  get attributes() { return [...this.map].map(([name, value]) => ({ name, value })); }
  getAttribute(k) { return this.map.has(k) ? this.map.get(k) : null; }
  setAttribute(k, v) { this.map.set(k, String(v)); }
  removeAttribute(k) { this.map.delete(k); }
  hasAttribute(k) { return this.map.has(k); }
  get isConnected() { return this.doc.documentElement.contains(this); }
  get firstElementChild() { return this.childNodes.find((n) => n.nodeType === 1) || null; }
  set innerHTML(html) {
    const into = this.content || this;
    into.textContent = "";
    parse(html, into, this.doc);
  }
  insertAdjacentHTML(where, html) {
    const box = new Element("div", this.doc);
    parse(html, box, this.doc);
    for (const n of [...box.childNodes].reverse()) this.insertBefore(n, this.firstChild);
  }
  walk(out = []) {
    for (const n of this.childNodes) if (n.nodeType === 1) { out.push(n); n.walk(out); }
    return out;
  }
  matches(sel) { return sel.split(",").some((one) => chain(this, one.trim().split(/\s+/))); }
  querySelectorAll(sel) { return this.walk().filter((n) => n.matches(sel)); }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  closest(sel) { let n = this; while (n && !(n.nodeType === 1 && n.matches(sel))) n = n.parentNode; return n; }
  getBoundingClientRect() { return { left: 0, top: 0, right: this.clientWidth, bottom: this.clientHeight }; }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  focus() { if (this.isConnected) this.doc.activeElement = this; }
  select() {}
  click() { if (!this.disabled) this.doc.fire("click", this); }
  get value() {
    if (this._value != null) return this._value;
    if (this.tagName === "SELECT") { const all = this.querySelectorAll("option"); return (all.find((o) => o.hasAttribute("selected")) || all[0])?.getAttribute("value") ?? ""; }
    return this.tagName === "TEXTAREA" ? this.textContent : this.getAttribute("value") ?? "";
  }
  set value(v) { this._value = String(v); }
  get checked() { return this._checked ?? this.hasAttribute("checked"); }
  set checked(v) { this._checked = v; }
  showModal() { assert.ok(!this.open); this.open = true; this.doc.activeElement = this; }
  close() {
    if (!this.open) return;
    this.open = false;
    queueMicrotask(() => (this.listeners.close || []).forEach((fn) => fn({ target: this })));
  }
}
for (const k of ["hidden", "disabled", "open"])
  Object.defineProperty(Element.prototype, k, { get() { return this.map.has(k); }, set(v) { v ? this.map.set(k, "") : this.map.delete(k); } });
for (const [k, attr] of [["id", "id"], ["className", "class"], ["type", "type"], ["title", "title"]])
  Object.defineProperty(Element.prototype, k, { get() { return this.map.get(attr) || ""; }, set(v) { this.map.set(attr, String(v)); } });
function one(n, s) {
  const bits = s.match(/^[\w-]+|#[\w-]+|\.[\w-]+|\[[^\]]+\]/g);
  assert.ok(bits && bits.join("") === s, "unsupported selector " + s);
  return bits.every((b) => {
    if (b[0] === "#") return n.id === b.slice(1);
    if (b[0] === ".") return n.classList.contains(b.slice(1));
    if (b[0] === "[") { const [, k, v] = b.match(/^\[([\w-]+)(?:="?([^"\]]*)"?)?\]$/); return n.hasAttribute(k) && (v === undefined || n.getAttribute(k) === v); }
    return n.tagName === b.toUpperCase();
  });
}
function chain(n, parts) {
  if (n.nodeType !== 1 || !one(n, parts.at(-1))) return false;
  if (parts.length === 1) return true;
  for (let p = n.parentNode; p; p = p.parentNode) if (chain(p, parts.slice(0, -1))) return true;
  return false;
}
function parse(html, root, doc) {
  const stack = [root];
  const token = /<!--[\s\S]*?-->|<!doctype[^>]*>|<\/([\w-]+)\s*>|<([\w-]+)((?:\s+[\w:-]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'>]+))?)*)\s*(\/?)>|[^<]+/gi;
  let at = 0;
  for (const m of html.matchAll(token)) {
    assert.equal(m.index, at, "markup broke near " + JSON.stringify(html.slice(at, at + 90)));
    at += m[0].length;
    const top = stack.at(-1);
    if (m[1]) {
      assert.equal(top.tagName, m[1].toUpperCase(), "unbalanced markup near " + html.slice(Math.max(0, m.index - 90), m.index + 20));
      stack.pop();
    } else if (m[2]) {
      const el = new Element(m[2].toLowerCase(), doc);
      for (const a of (m[3] || "").matchAll(/([\w:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g)) {
        assert.ok(!el.map.has(a[1]), "duplicate attribute " + a[1]);
        el.map.set(a[1], decode(a[2] ?? a[3] ?? a[4] ?? ""));
      }
      top.append(el);
      if (!m[4] && !VOID.has(m[2].toLowerCase())) stack.push(el);
    } else if (m[0][0] !== "<") top.append(new Node(3, decode(m[0])));
  }
  assert.equal(at, html.length, "markup broke near " + html.slice(at, at + 90));
  assert.equal(stack.length, 1, "unclosed " + stack.at(-1).tagName);
}

// ---- App -------------------------------------------------------------------
const tick = async () => { for (let i = 0; i < 30; i++) await null; };
async function start(state, options = {}) {
  let now = 50000, seq = 0;
  const epoch = 1.8e12, timers = new Map(), calls = [], saved = new Map(Object.entries(options.store || {})), errors = [];
  const doc = new Element("document", null);
  doc.doc = doc;
  const html = new Element("html", doc), root = new Element("body", doc);
  doc.append(html);
  html.append(root);
  Object.assign(doc, { documentElement: html, body: root, activeElement: root, hidden: false, title: "", hasFocus: () => true, execCommand: () => true, createElement: (t) => new Element(t, doc) });
  delete doc.hidden;
  let hidden = false;
  Object.defineProperty(doc, "hidden", { get: () => hidden, set: (v) => (hidden = v) });
  doc.fire = (type, target, more = {}) => {
    let stopped = false;
    const e = { type, target, preventDefault() { stopped = true; }, ...more };
    for (let n = target; n && n !== doc; n = n.parentNode) (n.listeners?.[type] || []).forEach((fn) => fn(e));
    (doc.listeners[type] || []).forEach((fn) => fn(e));
    return stopped;
  };
  parse(index.slice(index.indexOf("<body>") + 6, index.indexOf("</body>")), root, doc);
  const clock = (fn, ms, every) => { timers.set(++seq, { fn, at: now + (ms || 0), every: every ? ms : 0 }); return seq; };
  class FakeDate extends Date {
    constructor(...a) { a.length ? super(...a) : super(epoch + now); }
    static now() { return epoch + now; }
  }
  const server = { state, calls, hang: null, answer: {}, routes: {} };
  const windowEvents = {};
  const ctx = vm.createContext({
    document: doc, console: { error: (e) => errors.push(e), log() {} }, Date: FakeDate, performance: { now: () => now },
    setTimeout: (fn, ms) => clock(fn, ms), setInterval: (fn, ms) => clock(fn, ms, true),
    clearTimeout: (id) => timers.delete(id), clearInterval: (id) => timers.delete(id),
    location: { hash: "#ticket", pathname: "/", port: "1" }, history: { replaceState() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    localStorage: { getItem: (k) => saved.get(k) ?? null, setItem: (k, v) => saved.set(k, String(v)) },
    navigator: { userAgent: options.agent || "Mac", clipboard: { writeText: async (v) => void (server.copied = v), readText: async () => server.clip || "" } },
    matchMedia: () => ({ matches: !!options.dark, addEventListener() {} }), AbortSignal: {}, URL,
    addEventListener: (k, fn) => (windowEvents[k] = fn), close() {},
    ...(options.viewport ? { visualViewport: options.viewport, innerHeight: options.viewport.height } : {}),
    fetch: async (url, init) => {
      const route = url.replace("/api/", "").replace("system/", ""), data = init.body ? JSON.parse(init.body) : null;
      if (route !== "state" && route !== "session") calls.push(data?.Op ? [data.Op, data] : [route, data]);
      if (route === "state" && server.hang) await server.hang;
      if (route === "state" && server.down) throw Error("refused");
      let out = {}, status = 200;
      if (route === "session") out = { Key: "k" };
      else if (route === "state") out = structuredClone(server.state);
      else if (data?.Op) {
        const r = typeof server.answer === "function" ? await server.answer(data) : server.answer;
        if (r instanceof Error) [status, out] = [409, { Error: r.message }];
        else out = r || {};
      } else if (server.routes[route]) out = await server.routes[route](data);
      return { status, ok: status === 200, json: async () => out, blob: async () => ({ type: "" }) };
    },
    ...(options.android ? { LinkFlowAndroid: options.android } : {}),
  });
  vm.runInContext("var window = globalThis;", ctx);
  for (const name of scripts) vm.runInContext(web(name), ctx, { filename: name });
  const $ = (s) => doc.querySelector(s), run = (code) => vm.runInContext(code, ctx);
  const app = {
    ctx, doc, $, run, server, calls, errors, saved,
    all: (s) => doc.querySelectorAll(s),
    text: (s = "#shell") => $(s)?.textContent.replace(/\s+/g, " ").trim() ?? "",
    async advance(ms, each) {
      const end = now + ms;
      for (;;) {
        const due = [...timers].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        const [id, t] = due;
        now = Math.max(now, t.at);
        if (t.every) t.at += t.every;
        else timers.delete(id);
        each?.(now);
        t.fn();
        await tick();
      }
      now = end;
      await tick();
      assert.deepEqual(errors, []);
    },
    async click(target) {
      const el = typeof target === "string" ? $(target) : target;
      assert.ok(el, "missing " + target);
      assert.ok(!el.disabled, "disabled " + target);
      el.click();
      await tick();
      assert.deepEqual(errors, []);
    },
    act: (op, v) => app.click(`[data-act=${op}]` + (v == null ? "" : `[data-value="${v}"]`)),
    page: (p) => app.click(`#nav [data-page=${p}]`),
    async key(key, target = doc.activeElement, more = {}) { const stopped = doc.fire("keydown", target, { key, ...more }); await tick(); return stopped; },
    async next(change) { Object.assign(server.state, change); await app.advance(1200); },
  };
  windowEvents.DOMContentLoaded();
  await tick();
  assert.deepEqual(errors, []);
  return app;
}
const device = (ID, Name, Platform, more = {}) => ({ ID, Name, Platform, Online: true, Ready: true, Share: true, Active: false, ...more });
const lane = (ID, Owner, more = {}) => ({ ID, Owner, Name: ID + " 线路", Available: true, Status: "可用", Rx: 0, Tx: 0, Active: 0, Mbps: 0, Weight: 1, ...more });
const assist = (more = {}) => ({ Mode: "manual", Available: true, Phase: "manual", Reason: "", Target: "", Helpers: [], Busy: [], Unknown: [], ...more });
function group(more = {}) {
  return {
    Name: "工作电脑", Version: "3.5.0", Started: "2027-01-02T00:00:00Z", Profile: "host", Unified: true, LocalHost: true, LocalID: "host", HostID: "host", Target: "host", Pending: "",
    Mode: "pool", Online: true, Busy: false, Enabled: true, Manage: true, Connections: 4, Rx: 0, Tx: 0, DownMbps: 0, UpMbps: 0, SampleMS: 1000, Policy: "自适应", Adaptive: true,
    Backend: "manual", Proxy: "127.0.0.1:1", Interfaces: [], Extra: [], Domains: [], Events: [], Tools: [], MobileSupported: true,
    Devices: [device("host", "工作电脑", "Windows", { Active: true, SystemDevice: true }), device("router", "路由器", "OpenWrt", { SystemDevice: true }), device("phone", "手机", "Android")],
    Lanes: [lane("system-host", "host"), lane("system-router", "router"), lane("phone", "phone", { ObservedMS: 500 })],
    Assist: assist(), ...more,
  };
}
const asMember = (more = {}) => group({ Profile: "member", LocalHost: false, LocalID: "phone", Name: "手机", Share: false, ...more });
// Moves both clocks. Rates are bytes per second for each exit.
function flow(app, rates, host = 0) {
  return () => {
    const s = app.server.state;
    s.SampleMS += 550;
    s.Rx += host * 0.55;
    s.Lanes.forEach((l) => {
      l.Rx += (rates[l.ID] || 0) * 0.55;
      if (l.ObservedMS) l.ObservedMS += 550;
    });
  };
}
const actions = (app) => app.calls.filter(([k]) => !k.startsWith("update")).map(([k]) => k);

// ---- Tests -----------------------------------------------------------------
const roles = {
  主机: () => group(),
  管理成员: () => asMember(),
  只接入成员: () => asMember({ Manage: false, Connections: undefined, Events: null, Assist: undefined }),
  已绑定系统成员: () => asMember({ LocalID: "router", Tools: ["steam", "diagnostics", "router", "browser"] }),
  普通主机: () => group({ Unified: false, Assist: undefined }),
  普通成员: () => asMember({ Unified: false }),
  旧版控制端: () => group({ Unified: false, LocalHost: false, Profile: "classic", ControlOnly: true, LocalID: "phone", Assist: undefined, SampleMS: 0 }),
  系统视图: () => group({ Unified: false, Profile: "classic", ControlOnly: true, SystemView: true, HasSystem: true, LocalHost: false, Assist: undefined, Tools: ["steam", "diagnostics", "guide"] }),
  精简旧快照: () => ({ Name: "旧主机", Version: "3.4.2", Started: "", Profile: "host", LocalID: "a", HostID: "a", Target: "a", Mode: "off", Online: true, Manage: true, Devices: [{ ID: "a", Name: "旧主机", Online: true, Ready: true }], Lanes: [{ ID: "default", Owner: "a", Name: "默认", Available: true }] }),
};
test("every role renders every page without holes, in both themes", async () => {
  for (const [name, make] of Object.entries(roles))
    for (const dark of [false, true]) {
      const app = await start(make(), { dark });
      const nav = app.all("#nav button").map((b) => b.dataset.page);
      assert.deepEqual(nav, name === "旧版控制端" ? ["overview", "diagnose", "settings"] : ["overview", "downloads", "diagnose", "settings"], name);
      for (const page of [...nav, "events", "rules", "device"]) {
        app.run(`navigate(${JSON.stringify(page)}, S.Devices[0].ID)`);
        await app.advance(2300, flow(app, { "system-host": 1e6 }));
        assert.doesNotMatch(app.text(), /undefined|NaN|null|\[object|Infinity/, name + " " + page);
        const seen = app.all("#shell [id]").map((e) => e.id);
        assert.equal(new Set(seen.filter((v) => !/fill$|^(sky|ocean|stand|antenna|screen)$/.test(v))).size, seen.filter((v) => !/fill$|^(sky|ocean|stand|antenna|screen)$/.test(v)).length, "duplicate id on " + page);
        for (const b of app.all("#shell button")) assert.ok(b.textContent.trim() || b.getAttribute("aria-label") || b.dataset.act === "theme", "unnamed button " + b.dataset.act);
      }
      assert.equal(app.doc.documentElement.dataset.theme, dark ? "dark" : "light");
    }
});
test("home holds exactly two strategies and the old modes stay in settings", async () => {
  const app = await start(group());
  assert.deepEqual(app.all("#planPanel .plan b").map((b) => b.textContent.trim()), ["指定设备", "空闲互助"]);
  assert.equal(app.all("#overview [data-act=mode][data-value=rules]").length, 0);
  await app.page("settings");
  assert.deepEqual(app.all("[data-act=mode]").map((b) => b.dataset.value), ["pool", "local", "rules", "off"]);
  for (const op of ["policy", "switch-info", "router", "group", "rename", "themes", "unit", "update-check", "about", "quit", "export"]) assert.ok(app.$(`#other [data-act=${op}]`), op);
  await app.click("[data-act=mode][data-value=local]");
  assert.deepEqual(app.calls.at(-1), ["mode", { Op: "mode", Mode: "local" }]);
});
test("no operation from 3.4.2 lost its handler, and every button has one", () => {
  const source = ["actions.js", "downloads.js", "updates.js", "pages.js", "dialogs.js", "app.js"].map(web).join("\n");
  const old = "tool apps save-apps browser-setup browser-install copy-extension copy-extension-path browser-remove start-chrome ok-exit ok close search theme themes theme-set unit period more device tab pick choose mode check lane policy do-policy domains save-domains group pair switch-view rebind-host save-host-address invite mobile-off mobile-on mobile-invite do-mobile do-invite copy-link revoke join paste-code scan do-join closehub share forget leave rename save-name backend do-backend copyid copyproxy interfaces save-interfaces router save-router access switch-info export about quit file-paste file-start file-stop file-folder file-copy-hash file-refresh file-delete file-save file-quit".split(" ");
  const cases = new Set([...source.matchAll(/case "([\w-]+)"/g)].map((m) => m[1]));
  for (const op of old) assert.ok(cases.has(op), "lost " + op);
  const used = [...source.matchAll(/(?:\bbtn|\boption|\bfoot)\(\s*"([\w-]+)"/g), ...source.matchAll(/data-act="([\w-]+)"/g), ...index.matchAll(/data-act="([\w-]+)"/g)].map((m) => m[1]);
  for (const op of used) assert.ok(cases.has(op) || op.startsWith("update-"), "no handler for " + op);
  for (const hook of ["linkFlowBack", "linkFlowConnection", "linkFlowNotice", "linkFlowResumed", "linkFlowDownloadsChanged"]) assert.match(source, new RegExp("window\\." + hook + " = "));
});

test("without Assist the host is asked to upgrade and nothing new is sent", async () => {
  const app = await start(group({ Assist: undefined }));
  const card = app.$("[data-act=assist-on]");
  assert.ok(card.disabled);
  assert.match(card.textContent, /升级/);
  app.run(`handleAction("assist-on","")`);
  app.run(`handleAction("assist-off","")`);
  await tick();
  assert.deepEqual(app.calls, []);
  await app.act("manual");
  await app.act("choose", "phone");
  await app.act("ok");
  assert.deepEqual(app.calls.map(([, d]) => d), [{ Op: "select", ID: "phone" }]);
});
test("auto needs permission, readiness and availability, and reasons are escaped", async () => {
  const app = await start(group({ Assist: assist({ Available: false, Reason: '<img src=x onerror=1>忙闲数据不足' }) }));
  assert.ok(app.$("[data-act=assist-on]").disabled);
  assert.match(app.text("#planPanel"), /<img src=x onerror=1>忙闲数据不足/);
  assert.equal(app.all("#planPanel img").length, 0);
  await app.next({ Assist: assist(), Pending: "phone" });
  assert.ok(app.$("[data-act=assist-on]").disabled);
  await app.next({ Pending: "", Online: false });
  assert.ok(app.$("[data-act=assist-on]").disabled);
  await app.next({ Online: true, Manage: false });
  assert.equal(app.$("[data-act=assist-on]"), null);
  assert.match(app.text("#planPanel"), /由主机选择/);
  await app.next({ Manage: true });
  assert.ok(!app.$("[data-act=assist-on]").disabled);
});
test("enabling auto waits for the host to report it, and a refusal is shown", async () => {
  const app = await start(group());
  await app.act("assist-on");
  assert.deepEqual(app.calls, [["assist", { Op: "assist", Mode: "auto" }]]);
  await app.advance(3000);
  assert.match(app.text("#receipt"), /等待状态生效/);
  assert.equal(app.$("[data-act=assist-on]").getAttribute("aria-pressed"), "false");
  await app.next({ Assist: assist({ Mode: "auto", Phase: "waiting", Unknown: ["phone"] }) });
  assert.match(app.text("#receipt"), /空闲互助已开启/);
  assert.match(app.text("#planPanel"), /正在学习/);
  assert.match(app.text("#planPanel"), /未知 1手机/);
  await app.advance(7000);
  assert.ok(app.$("#receipt").hidden);

  const refused = await start(group());
  refused.server.answer = () => Error("成员版本过旧");
  await refused.act("assist-on");
  assert.match(refused.text("#receipt"), /没有完成：开启空闲互助。成员版本过旧/);
  assert.equal(refused.$("[data-act=assist-on]").getAttribute("aria-pressed"), "false");
});
test("a local download is mentioned before the receiver may move", async () => {
  const app = await start(group({ Download: { Running: true, State: "下载中", Name: "a.iso", Received: 5, Total: 10, Rate: 1 } }));
  await app.act("assist-on");
  assert.deepEqual(app.calls, []);
  assert.match(app.text("#modal"), /本机正在下载/);
  await app.act("ok");
  assert.deepEqual(actions(app), ["assist"]);
});
test("each assist phase, role and odd payload reads clearly", async () => {
  const app = await start(group({ Assist: assist({ Mode: "auto", Phase: "active", Target: "host", Helpers: ["phone"], Busy: ["router"], RouterClients: 3 }) }));
  assert.match(app.text("#planPanel"), /互助中.*协助 1手机.*忙碌 1路由器保留自己的网络/);
  assert.match(app.text("#members"), /忙碌 · 保留自己的网络 · 3 台终端/);
  assert.match(app.text("#members"), /空闲 · 可协助/);
  assert.match(app.text("#mainHero"), /1 台空闲设备可协助/);
  assert.match(app.text("#membersFoot"), /新连接可用 2 \/ 3/);
  assert.equal(app.run("available().length"), 3);
  assert.equal(app.run("forNewConnections().length"), 2);
  assert.match(app.text("#health"), /空闲互助/);
  for (const [phase, label] of [["holding", "保持当前"], ["switching", "正在调整"], ["unavailable", "暂不可用"], ["waiting", "等待需求"], ["v9-new", "状态未知"]]) {
    await app.next({ Assist: { Mode: "auto", Available: true, Phase: phase, Helpers: null, Busy: null, Unknown: null } });
    assert.match(app.text("#planPanel"), new RegExp(label));
  }
  await app.next({ Assist: assist({ Mode: "auto", Phase: "active" }), Devices: [device("host", "工作电脑", "Windows"), device("phone", "手机", "Android")] });
  assert.doesNotMatch(app.text("#mainHero"), /正在接收加速/);
  assert.match(app.text("#planPanel"), /等待确认/);
  await app.next({ Assist: { Mode: "turbo" } });
  assert.match(app.text("#planPanel"), /状态未知/);
});
test("router client counts require automatic measurement and one gateway", async () => {
  const on = [device("host", "工作电脑", "Windows"), device("router", "路由器", "OpenWrt", { Active: true })];
  const app = await start(group({ Target: "router", Enabled: false, Devices: on, Assist: assist() }));
  assert.match(app.text("#mainHero"), /Wi-Fi 或有线终端/);
  assert.doesNotMatch(app.text("#mainHero"), /终端数未知/);
  const receiving = { Mode: "auto", Phase: "active", Target: "router" };
  await app.next({ Assist: assist(receiving) });
  assert.match(app.text("#mainHero"), /终端数未知/);
  await app.next({ Assist: assist({ ...receiving, RouterClients: 0 }) });
  assert.match(app.text("#mainHero"), /暂无符合条件的活跃终端/);
  await app.next({ Assist: assist({ ...receiving, RouterClients: 2 }) });
  assert.match(app.text("#mainHero"), /2 台终端有符合条件的流量/);
  await app.next({ Devices: [...on, device("second", "另一台路由器", "OpenWrt")] });
  assert.doesNotMatch(app.text("#mainHero") + app.text("#members"), /2 台终端/);
});
test("an unconfirmed automatic target supersedes stale routing only in waiting labels", async () => {
  const app = await start(group({ Assist: assist({ Mode: "auto", Phase: "switching", Target: "router" }) }));
  for (const id of ["#mainHero", "#receipt"]) assert.match(app.text(id), /等待 路由器 确认/);
  assert.doesNotMatch(app.text("#mainHero"), /正在接收/);
  assert.equal(app.run("can()"), false);
  assert.equal(app.run("canLeaveAuto()"), true);
  await app.next({ Pending: "phone" });
  assert.match(app.text("#mainHero"), /等待 手机 确认/);
  await app.next({ Pending: "", Assist: assist({ Mode: "auto", Phase: "active", Target: "host" }) });
  assert.match(app.text("#mainHero"), /正在接收加速/);
});
test("a consumed or replaced invitation is cleared on the next snapshot", async () => {
  for (const change of [{ InvitationActive: false }, { InvitationUntilMS: 1900000000001 }]) {
    const app = await start(group({ InvitationActive: false }));
    app.server.answer = () => {
      Object.assign(app.server.state, { InvitationActive: true, InvitationUntilMS: 1900000000000 });
      return { Value: "lfc1.invite", QR: "data:image/png;base64,AA" };
    };
    for (const op of ["group", "invite", "do-invite"]) await app.act(op);
    assert.match(app.text("#modal"), /lfc1\.invite/);
    await app.next(change);
    assert.equal(app.run("invite"), null);
    assert.equal(app.run("lastLink"), "");
    assert.equal(app.$("#modal").open, false);
    await app.act("group");
    assert.equal(app.all("[data-act=show-invite]").length, 0);
  }
});
test("closing the software keyboard, changing pages and composing text restore navigation", async () => {
  let resize;
  const viewport = { height: 776, scale: 1, addEventListener: (name, fn) => { if (name === "resize") resize = fn; } };
  const app = await start(group(), { viewport });
  await app.act("search");
  const search = app.$("#find");
  search.focus();
  viewport.height = 398;
  resize();
  assert.equal(app.doc.body.classList.contains("typing"), true);
  viewport.height = 776;
  resize();
  assert.equal(app.doc.body.classList.contains("typing"), false);
  viewport.height = 398;
  resize();
  app.run('navigate("settings")');
  assert.equal(app.doc.body.classList.contains("typing"), false);
  await app.act("rename");
  const field = app.$("#modal input");
  assert.ok(field);
  await app.key("Enter", field, { isComposing: true });
  await app.key("Enter", field, { keyCode: 229 });
  field.readOnly = true;
  await app.key("Enter", field);
  assert.deepEqual(actions(app), []);
  assert.ok(app.$("#modal").open);
});
test("direct lane details, DNS hints, legacy counters and router link restrictions", async () => {
  const app = await start(group({ Lanes: [lane("system-host", "host", { DNSIssue: "lookup" }), lane("system-router", "router")], SampleMS: 0 }));
  assert.match(app.run("contribution().label"), /瞬时速率/);
  assert.equal(app.run("contribution().ready"), false);
  assert.match(app.run("finding()[1]"), /解析受限/);
  await app.click('#members [data-act=lane][data-value="system-host"]');
  assert.ok(app.$("#modal").open);
  await app.act("close");
  await app.next({ RouterURL: "javascript:void(0)" });
  assert.equal(app.run("routerLink()"), "");
  await app.next({ RouterURL: "https://router.invalid/" });
  assert.match(app.run("routerLink()"), /https:\/\/router\.invalid/);
});
test("backend, sharing and rules follow local capabilities after a state change", async () => {
  const app = await start(asMember({ Unified: false, Enabled: false }));
  await app.page("settings");
  assert.equal(app.run("canChangeBackend()"), true);
  for (const reason of [{ Enabled: true }, { Busy: true }, { Pending: "host" }, { Unified: true, LocalID: "router" }]) {
    await app.next({ Enabled: false, Busy: false, Pending: "", ...reason });
    assert.equal(app.run("canChangeBackend()"), false);
    assert.ok(app.all("#other [data-act=backend]").every((b) => b.disabled));
  }
  await app.next({ Manage: false, SystemView: true, Profile: "classic", Unified: false });
  app.run('navigate("rules")');
  assert.equal(app.all("[data-act=apps]").length, 0);
  await app.next({ Profile: "member", SystemView: false, ControlOnly: true });
  assert.equal(app.all("[data-act=domains]").length, 0);
  app.run('navigate("settings")');
  assert.equal(app.all("#other [data-act=share]").length, 0);
  await app.next({ Profile: "host", LocalHost: true, ControlOnly: false, LocalID: "host", Manage: true, Listen: "", SavedListen: "127.0.0.1:1", Devices: [device("host", "工作电脑", "Windows")] });
  assert.match(app.text("#other"), /已保存监听设置/);
  assert.equal(app.all("#other [data-act=closehub]").length, 1);
});
test("a download with a revised unknown size drops the old progress value", async () => {
  const app = await start(group({ Version: undefined }));
  app.run('drawUpdate({Phase:"downloading", Bytes:20, Total:100})');
  const progress = app.$("#modal progress");
  assert.equal(progress.getAttribute("value"), "20");
  app.run('drawUpdate({Phase:"downloading", Bytes:30, Total:0})');
  assert.equal(app.$("#modal progress"), progress);
  assert.equal(progress.getAttribute("value"), null);
  assert.match(app.text("#modal"), /总大小未知/);
  assert.doesNotMatch(app.text("#modal") + app.run("updateSummary()"), /undefined|NaN|20%/);
});
test("all advanced modes confirm before enabling, and pending work cannot block opting out", async () => {
  for (const mode of ["off", "rules", "local"]) {
    const app = await start(group({ Mode: mode, Enabled: mode !== "off", Connections: 0 }));
    await app.act("assist-on");
    assert.deepEqual(actions(app), []);
    assert.match(app.text("#modal"), /切换到多路加速/);
    await app.act("ok");
    assert.deepEqual(actions(app), ["assist"]);
    assert.equal(app.calls[0][1].Mode, "auto");
  }
  for (const reason of [{ Busy: true }, { Pending: "phone" }]) {
    const app = await start(group({ ...reason, Assist: assist({ Mode: "auto", Phase: "switching", Target: "phone" }) }));
    await app.act("manual");
    await app.act("assist-off");
    assert.deepEqual(actions(app), ["assist"]);
    assert.equal(app.calls[0][1].Mode, "manual");
  }
});
test("leaving auto keeps the receiver, picks another, or restores the network", async () => {
  const auto = () => group({ Assist: assist({ Mode: "auto", Phase: "active", Target: "host" }) });
  let app = await start(auto());
  await app.act("manual");
  assert.match(app.text("#modal"), /保留当前接收端 · 工作电脑/);
  await app.act("assist-off");
  assert.deepEqual(app.calls, [["assist", { Op: "assist", Mode: "manual" }]]);
  await app.next({ Assist: assist() });
  assert.match(app.text("#receipt"), /已回到指定设备/);
  assert.match(app.text("#mainHero"), /正在接收加速.*工作电脑/);

  app = await start(auto());
  await app.act("manual");
  await app.act("choose", "phone");
  assert.match(app.text("#modal"), /退出空闲互助/);
  await app.act("ok");
  assert.deepEqual(app.calls.map(([, d]) => d), [{ Op: "select", ID: "phone" }]);

  app = await start(auto());
  await app.act("mode", "off");
  assert.match(app.text("#modal"), /退出空闲互助/);
  await app.act("ok");
  assert.deepEqual(app.calls.map(([, d]) => d), [{ Op: "mode", Mode: "off" }]);
  await app.next({ Mode: "off", Enabled: false });
  assert.doesNotMatch(app.text("#receipt"), /已恢复/);
  await app.next({ Assist: assist() });
  assert.match(app.text("#receipt"), /已恢复原网络/);

  app = await start(group({ Mode: "off", Enabled: false, Assist: assist({ Mode: "auto", Phase: "waiting" }) }));
  assert.match(app.text("#mainHero"), /等待需求/);
  await app.act("mode", "off");
  await app.act("ok");
  assert.deepEqual(actions(app), ["mode"]);
});

test("a later policy from another controller supersedes the last receipt immediately", async () => {
  const current = assist({ Mode:"auto", Phase:"active", Target:"host" });
  const app = await start(group({ Assist:current }));
  await app.act("manual");
  await app.act("assist-off");
  await app.next({ Assist: assist() });
  assert.match(app.text("#receipt"), /已回到指定设备/);
  await app.next({ Assist: current });
  assert.ok(app.$("#receipt").hidden);
  assert.match(app.text("#health"), /空闲互助/);
});

test("a pending switch never becomes the headline", async () => {
  const app = await start(group());
  assert.match(app.text("#mainHero"), /正在接收加速.*工作电脑/);
  await app.act("pick");
  await app.act("choose", "phone");
  await app.act("ok");
  await app.next({ Pending: "phone", Target: "host" });
  assert.match(app.text("#mainHero"), /等待 手机 确认.*上次确认的接收端：工作电脑/);
  assert.doesNotMatch(app.text("#mainHero"), /正在接收加速/);
  assert.equal(app.$("#mainHero .tag"), null, "no identity badge for a device that has not confirmed");
  assert.ok(app.$("#mainHero [data-act=mode]").disabled, "restore follows the existing readiness rule");
  await app.advance(31000);
  assert.match(app.text("#receipt"), /仍在等待/);
  await app.next({ Pending: "" });
  assert.doesNotMatch(app.text("#receipt"), /失败|没有完成|已由/);
  await app.next({ Target: "phone", Enabled: false, Devices: [device("host", "工作电脑", "Windows"), device("phone", "手机", "Android", { Active: true })] });
  assert.match(app.text("#receipt"), /已由 手机 接收加速/);
  assert.match(app.text("#mainHero"), /正在接收加速.*手机/);
  await app.next({ Pending: "host" });
  await app.advance(120000);
  assert.equal(actions(app).length, 1, "never resent");
});
test("a receipt that is never confirmed says so", async () => {
  const app = await start(group());
  await app.act("pick");
  await app.act("choose", "phone");
  await app.act("ok");
  await app.advance(112000);
  assert.match(app.text("#receipt"), /暂未确认/);
  await app.act("receipt-close");
  assert.ok(app.$("#receipt").hidden);
});
test("an offline snapshot saying off does not prove the network was restored", async () => {
  const app = await start(group());
  await app.act("mode", "off");
  await app.next({ Online: false, Mode: "off", Enabled: false });
  assert.doesNotMatch(app.text("#receipt"), /已恢复/);
  assert.match(app.text("#mainHero"), /未连接/);
});

test("shared exits keep their own clock and the total matches the unit", async () => {
  const app = await start(group(), { store: { "linkflow.unit": "MB/s" } });
  await app.advance(1100);
  const s = app.server.state;
  s.Lanes[2].ObservedMS += 1000;
  s.Lanes[2].Rx += 2e6;
  await app.advance(1100);
  assert.equal(app.run("tracks.get('phone').rate"), 16);
  assert.equal(app.run("samples.length"), 1);
  await app.advance(70000, flow(app, { "system-host": 6e6, "system-router": 3e6, phone: 1e6 }, 12e6));
  // The mock moves its clock on every timer, so read the ratio rather than wall time.
  const share = app.run("(() => { const c = contribution(); return JSON.stringify({ ready: c.ready, by: [...c.by], total: c.total }); })()");
  const { ready, by, total } = JSON.parse(share);
  assert.ok(ready);
  assert.deepEqual(by.map(([k, v]) => [k, Math.round((100 * v) / total)]), [["host", 60], ["router", 30], ["phone", 10]]);
  assert.match(app.text(".telemetry"), /出口合计10\.0/);
  assert.match(app.text("#members"), /60\.0%.*30\.0%.*10\.0%/);
  assert.match(app.text("#members"), /6\.00/);
  await app.act("source", "host");
  assert.match(app.text(".telemetry"), /接收12\.0/);
  await app.act("unit");
  assert.match(app.text(".telemetry"), /接收96\.0/);
  assert.equal(app.saved.get("linkflow.unit"), "Mbps");
});
test("a silent source is delayed, leaves a gap and restarts from a baseline", async () => {
  const app = await start(group({ DownMbps: 50 }));
  await app.advance(20000, flow(app, { "system-host": 1e6 }, 1e6));
  await app.advance(1100);
  const before = app.run("samples.length");
  await app.advance(9000);
  assert.match(app.text(".telemetry"), /数据延迟/);
  assert.match(app.text(".telemetry"), /出口合计—/);
  assert.equal(app.run("samples.length"), before);
  app.server.state.SampleMS += 2000;
  await app.advance(1100);
  assert.equal(app.run("latest.rx"), null);
  app.server.state.SampleMS += 1000;
  await app.advance(1100);
  assert.equal(app.run("latest.rx"), 0);
  assert.equal(app.run("last(samples).gap"), true);
  assert.ok(app.run("samples.length") > before);
});
test("one exit restarting its counter leaves the others alone", async () => {
  const app = await start(group());
  await app.advance(20000, flow(app, { "system-host": 1e6, phone: 1e6 }));
  const kept = app.run("tracks.get('system-host').segs.length");
  const s = app.server.state;
  s.Lanes[2].Rx = 10;
  s.Lanes[2].ObservedMS += 1000;
  s.SampleMS += 1000;
  s.Lanes[0].Rx += 1e6;
  await app.advance(1100);
  assert.equal(app.run("tracks.get('phone').rate"), null);
  assert.equal(app.run("tracks.get('system-host').segs.length"), kept + 1);
  assert.match(app.text("#members"), /正在采样/);
});
test("contribution disappears outside pool mode instead of going stale", async () => {
  const app = await start(group());
  await app.advance(30000, flow(app, { "system-host": 3e6, phone: 1e6 }));
  assert.match(app.text("#members"), /%/);
  await app.next({ Mode: "rules", Lanes: [lane("system-host", "host", { Mbps: 20 })] });
  assert.doesNotMatch(app.text("#members"), /%/);
  assert.match(app.text("#membersInfo"), /不统计贡献.*瞬时/);
  assert.match(app.text("#members"), /20\.0/);
  assert.equal(app.$("[data-act=source]"), null);
  assert.match(app.text("#planPanel"), /主机正在使用/);
});
test("a request that never returns still ages on screen", async () => {
  const app = await start(group());
  await app.advance(3000, flow(app, { "system-host": 1e6 }));
  let release;
  app.server.hang = new Promise((r) => (release = r));
  await app.advance(7000);
  assert.match(app.text("#mainHero"), /数据延迟/);
  assert.match(app.text("#members"), /数据延迟/);
  assert.ok(app.$("[data-act=pick]").disabled);
  await app.advance(10000);
  assert.match(app.text("#mainHero"), /未连接.*上次确认的接收端：工作电脑/);
  assert.match(app.text(".telemetry"), /无法连接本机服务/);
  assert.match(app.text(".telemetry"), /出口合计—/);
  app.server.hang = null;
  release();
  await app.advance(2300);
  assert.match(app.text("#mainHero"), /正在接收加速/);
});
test("no task, no reply and a single exit are told apart", async () => {
  const app = await start(group({ Connections: 0 }));
  const idle = () => { app.server.state.SampleMS += 550; app.server.state.Lanes.forEach((l) => l.ObservedMS && (l.ObservedMS += 550)); };
  await app.advance(13000, idle);
  assert.match(app.text(".telemetry"), /没有检测到下载任务/);
  app.server.state.Connections = 3;
  await app.advance(2200, idle);
  assert.match(app.text(".telemetry"), /已有连接，但 \d+ 秒没有收到数据/);
  app.server.state.Lanes = [lane("system-host", "host", { Rx: 0 })];
  await app.advance(4000, flow(app, { "system-host": 1e6 }));
  assert.match(app.text(".telemetry"), /只有 1 条可用出口/);
});
test("a lasting drop is reported as an observation, not a cause", async () => {
  const app = await start(group());
  await app.advance(120000, flow(app, { "system-host": 4e6, phone: 2e6 }));
  assert.doesNotMatch(app.text(".telemetry"), /低于/);
  await app.advance(12000, flow(app, { "system-host": 8e5, phone: 2e5 }));
  assert.doesNotMatch(app.text(".telemetry"), /低于/);
  await app.advance(36000, flow(app, { "system-host": 8e5, phone: 2e5 }));
  assert.match(app.text(".telemetry"), /当前 8\.\d+ Mbps，低于近 5 分钟的高点 \d+\.\d Mbps/);
  await app.page("diagnose");
  assert.match(app.text("#other"), /不能确定是服务器、路由还是线路/);
});
test("a member without permission sees no dead controls", async () => {
  const app = await start(asMember({ Manage: false }));
  for (const page of ["overview", "diagnose", "settings"]) {
    await app.page(page);
    assert.deepEqual(app.all("#body button").filter((b) => b.disabled).map((b) => b.dataset.act), page === "settings" ? ["backend"] : [], page);
  }
  assert.match(app.text("#other"), /请先恢复原网络再更改/, "the one locked control explains itself");
});
test("missing counters are not failures counted as zero", async () => {
  const app = await start(group({ Lanes: [lane("system-host", "host"), lane("phone", "phone", { ObservedMS: 9 }), lane("old", "phone", { Weight: undefined, Active: undefined })] }));
  await app.page("diagnose");
  await app.act("lane", "phone");
  assert.match(app.text("#modal"), /尝试 0 次/);
  await app.act("close");
  await app.act("lane", "old");
  assert.match(app.text("#modal"), /不提供连接计数/);
  assert.match(app.text("#modal"), /调度权重—/);
  assert.match(app.text("#modal"), /参考容量未测/);
});
test("the curve is readable from the keyboard", async () => {
  const app = await start(group());
  await app.advance(20000, flow(app, { "system-host": 1e6 }));
  const plot = app.$("#plot");
  plot.focus();
  await app.key("End");
  const first = app.text("#plot-read");
  assert.match(first, /出口合计/);
  await app.key("ArrowLeft");
  assert.notEqual(app.text("#plot-read"), first);
  assert.ok(!plot.querySelector(".cursor").hidden);
  await app.key("Escape");
  assert.ok(plot.querySelector(".cursor").hidden);
});

test("live updates keep nodes, scrolling and opened details", async () => {
  const app = await start(group({ Lanes: [lane("system-host", "host"), lane("system-b", "host"), lane("phone", "phone", { ObservedMS: 500 })], Connections: 0 }));
  const row = app.$('[data-act=device][data-value="phone"]'), plot = app.$("#plot"), details = app.$(".laneList");
  details.open = true;
  row.focus();
  app.$("#members").scrollTop = 40;
  await app.advance(15000, flow(app, { "system-host": 2e6 }));
  assert.equal(app.$('[data-act=device][data-value="phone"]'), row);
  assert.equal(app.$("#plot"), plot, "the plot survives a finding appearing above it");
  assert.equal(app.$(".laneList"), details);
  assert.ok(details.open);
  assert.equal(app.doc.activeElement, row);
  assert.equal(app.$("#members").scrollTop, 40);
});
test("the cancel button of a running file is one stable target", async () => {
  const app = await start(group({ Download: { Running: true, State: "下载中", Name: "a.iso", Received: 1e6, Total: 1e9, Rate: 12.5e6 } }));
  await app.page("downloads");
  const stop = app.$("[data-act=file-stop]");
  for (let i = 0; i < 8; i++) {
    app.server.state.Download.Received += 13.75e6;
    await app.advance(1100);
  }
  assert.equal(app.$("[data-act=file-stop]"), stop);
  assert.match(app.text("#file-current"), /100 Mbps · 剩余约 1 分钟/);
  await app.advance(12000);
  assert.match(app.text("#file-current"), /秒没有收到新数据/);
  Object.assign(app.server.state.Download, { State: "计算摘要", Total: -1 });
  await app.advance(1100);
  assert.match(app.text("#file-current"), /已接收 .*总大小未知/);
  assert.doesNotMatch(app.text("#file-current"), /没有收到新数据/);
  await app.click(stop);
  assert.equal(app.calls.at(-1)[0], "cancel-download");
});
test("a half-written link survives another page", async () => {
  const app = await start(group());
  await app.page("downloads");
  const url = app.$("#file-url");
  url.value = "https://example.com/a";
  app.doc.fire("input", url);
  await app.page("settings");
  await app.page("downloads");
  assert.equal(app.$("#file-url").value, "https://example.com/a");
});
test("rows keep their order, long groups fold, search and filters work", async () => {
  const many = Array.from({ length: 9 }, (_, i) => device("d" + i, "设备" + i, "Linux", { Online: i !== 4 }));
  const app = await start(group({ Devices: [...many, device("host", "工作电脑", "Windows", { Active: true })] }));
  const order = () => app.all("#members .member").map((b) => b.dataset.value);
  assert.deepEqual(order(), ["host", "d0", "d1", "d2", "d3", "d4", "orphan"].slice(0, 6).concat(""));
  app.server.state.Devices.reverse();
  await app.advance(1200);
  assert.deepEqual(order().slice(0, 3), ["host", "d0", "d1"]);
  await app.act("member-all");
  assert.equal(order().length, 11);
  await app.key("k", app.doc.body, { ctrlKey: true });
  assert.equal(app.doc.activeElement.id, "find");
  app.$("#find").value = "设备7";
  app.doc.fire("input", app.$("#find"));
  assert.deepEqual(order(), ["d7"]);
  await app.key("Escape");
  assert.ok(app.$(".searchBox").hidden);
  await app.act("search");
  await app.act("member-kind", "offline");
  assert.deepEqual(order(), ["d4"]);
  assert.match(app.text("#members"), /离线 · 配对保留/);
});

test("navigation works during a slow request and late results leave new dialogs alone", async () => {
  const app = await start(group());
  let finish;
  app.server.answer = () => new Promise((r) => (finish = r));
  await app.page("settings");
  await app.act("rename");
  await app.act("save-name");
  await app.act("close");
  await app.page("diagnose");
  assert.match(app.text("#other"), /现在的情况/);
  await app.act("lane", "phone");
  app.run(`handleAction("policy","")`);
  app.run("modal.close()");
  await tick();
  await app.act("policy");
  assert.match(app.text("#toast"), /上一项操作还在处理/);
  await app.act("lane", "phone");
  finish({});
  await tick();
  await app.advance(3000);
  assert.ok(app.$("#modal").open);
  assert.match(app.text("#modal"), /phone 线路/);
  assert.equal(actions(app).length, 1);
});
test("sharing belongs to its owner: confirm on, one tap off", async () => {
  for (const [name, make] of Object.entries(roles)) {
    const app = await start(make());
    assert.equal(!app.$("#shareStrip").hidden, ["管理成员", "只接入成员", "普通成员"].includes(name), name);
  }
  const app = await start(asMember());
  const toggle = () => app.$("#shareStrip [role=switch]");
  assert.equal(toggle().getAttribute("aria-checked"), "false");
  await app.click(toggle());
  assert.match(app.text("#modal"), /套餐流量.*上传流量.*配对保留/);
  assert.deepEqual(app.calls, []);
  await app.act("ok");
  await app.next({ Share: true });
  assert.equal(toggle().getAttribute("aria-checked"), "true");
  await app.click(toggle());
  assert.deepEqual(app.calls.map(([, d]) => d), [{ Op: "share", Share: true }, { Op: "share", Share: false }]);
  assert.ok(!app.$("#modal").open);
});
test("not ready and offline are never described as a permanent limit", async () => {
  const app = await start(group({ Devices: [device("host", "主机", "Windows", { Active: true }), device("router", "路由器", "OpenWrt", { Ready: false, SystemDevice: true }), device("phone", "手机", "Android", { Online: false, Share: false })] }));
  assert.match(app.text("#members"), /共享中 · 暂不可接收/);
  assert.match(app.text("#members"), /离线 · 配对保留/);
  for (const name of scripts) assert.doesNotMatch(web(name), /仅提供出口|不支持接收/);
});

test("an invitation can be found again, expires visibly and is wiped", async () => {
  const app = await start(group());
  let finish;
  app.server.answer = (d) => (d.Op === "invite" ? new Promise((r) => (finish = r)) : {});
  await app.act("group");
  await app.act("invite");
  await app.act("do-invite");
  app.run("window.linkFlowBack()");
  await tick();
  finish({ Value: "lfc1.secret", QR: "data:image/png;base64,AA" });
  await app.advance(100);
  assert.ok(!app.$("#modal").open, "a dismissed request stays dismissed");
  assert.match(app.text("#toast"), /可在添加设备中查看/);
  await app.act("group");
  await app.act("show-invite");
  assert.match(app.text("#modal"), /lfc1\.secret/);
  app.$("#modal").listeners.click.forEach((fn) => fn({ target: app.$("#modal"), clientX: -5, clientY: -5 }));
  assert.ok(app.$("#modal").open, "the backdrop does not discard a code");
  await app.act("copy-link");
  assert.equal(app.server.copied, "lfc1.secret");
  assert.match(app.text("#dialog-status"), /已复制/);
  await app.advance(601000);
  assert.match(app.text("#modal"), /连接码已过期/);
  assert.equal(app.all("#modal img").length, 0);
  assert.equal(app.run("invite"), null);
  await app.act("close");
  app.server.answer = { Value: "lfc1.two", QR: "" };
  await app.act("group");
  await app.act("invite");
  await app.act("do-invite");
  await app.act("revoke");
  assert.equal(app.run("invite"), null);
  await app.act("group");
  await app.act("invite");
  await app.act("do-invite");
  assert.ok(app.run("!!invite"));
  await app.next({ HostID: "router" });
  assert.equal(app.run("invite"), null);
});
test("a scan finished after the page was rebuilt still reaches the form", async () => {
  const code = "lfc2." + "a".repeat(100);
  const app = await start({ ...roles.精简旧快照() });
  app.run(`window.linkFlowConnection(${JSON.stringify(code)})`);
  await tick();
  assert.equal(app.$("#invite-code").value, code);
  assert.match(app.text("#dialog-status"), /请确认连接/);
  assert.deepEqual(app.calls, []);
  const paired = await start(asMember());
  paired.run(`window.linkFlowConnection(${JSON.stringify(code)})`);
  await tick();
  assert.ok(!paired.$("#modal").open);
  assert.match(paired.text("#toast"), /已有设备组/);
});
test("a cross-network retry pauses in the background and resumes", async () => {
  const app = await start({ ...roles.精简旧快照() });
  app.ctx.code = "lfc2." + "b".repeat(100);
  app.run("window.linkFlowConnection(code)");
  let tries = 0;
  app.run("call = ((old) => async (route, data, ...rest) => { if (data?.Op === 'join') { tried(); const e = Error('x'); e.retryMobile = true; throw e; } return old(route, data, ...rest); })(call)".replace("tried()", "globalThis.tries = (globalThis.tries || 0) + 1"));
  await app.act("do-join");
  app.doc.hidden = true;
  await app.advance(8000);
  assert.equal(app.run("tries"), 1);
  app.doc.hidden = false;
  await app.advance(1500);
  assert.equal(app.run("tries"), 2);
  await app.act("close");
  await app.advance(20000);
  assert.equal(app.run("tries"), 2);
});
test("Android back unwinds one level at a time", async () => {
  const app = await start(group());
  const back = async () => { const r = app.run("window.linkFlowBack()"); await tick(); return r; };
  for (const [page, parent] of [["rules", "settings"], ["events", "diagnose"], ["device", "overview"]]) {
    app.run(`navigate("${page}", "phone")`);
    await app.act("more");
    assert.equal(await back(), true);
    assert.ok(!app.$("#modal").open);
    assert.equal(await back(), true);
    assert.equal(app.run("page"), parent);
  }
  await app.act("search");
  assert.equal(await back(), true);
  assert.ok(app.$(".searchBox").hidden);
  assert.equal(await back(), false);
});

const release = (Phase, more = {}) => ({ Phase, Current: "3.5.0", Latest: "3.6.0", File: "a.zip", SHA256: "hash", Install: "windows", Bytes: 5, Total: 10, ...more });
test("closing the update window keeps the download, cancel stops it", async () => {
  const app = await start(group());
  let phase = release("current");
  Object.assign(app.server.routes, { "update/status": () => phase, "update/check": () => (phase = release("available")), "update/download": () => (phase = release("downloading")), "update/cancel": () => (phase = release("cancelled")) });
  const updates = () => app.calls.map(([k]) => k).filter((k) => k.startsWith("update") && k !== "update/status");
  await app.page("settings");
  await app.act("update-check");
  await app.click("#modal [data-act=update-download]");
  app.run("window.linkFlowBack()");
  await app.advance(6000);
  assert.deepEqual(updates(), ["update/check", "update/download"]);
  assert.match(app.text("#other"), /正在下载 3\.6\.0 · 50%/);
  await app.act("update-check");
  assert.match(app.text("#modal"), /正在下载 3\.6\.0/);
  assert.deepEqual(updates(), ["update/check", "update/download"], "an existing download is picked up, not restarted");
  await app.act("update-cancel");
  assert.equal(updates().at(-1), "update/cancel");
  phase = release("downloading", { Total: 0 });
  await app.act("update-check");
  assert.match(app.text("#modal"), /总大小未知/);
  await app.act("close");
  phase = release("ready");
  await app.advance(3000);
  assert.match(app.text("#update-notice"), /3\.6\.0 已下载/);
});
test("installing waits for a running file on Windows and Android", async () => {
  const running = { Running: true, State: "下载中", Name: "a", Received: 1, Total: 9 };
  const installed = [];
  const android = { installUpdate: (v) => installed.push(v) };
  for (const Install of ["windows", "android", "folder"]) {
    const app = await start(group({ Download: running }), { android });
    Object.assign(app.server.routes, { "update/status": () => release("ready", { Install }), "update/install": () => release("ready", { Install }) });
    const installs = () => app.calls.filter(([k]) => k === "update/install").length;
    await app.page("settings");
    await app.act("update-check");
    const go = `#modal [data-act=update-${Install === "android" ? "apk" : "install"}]`;
    await app.click(go);
    assert.equal(installs(), Install === "folder" ? 1 : 0);
    assert.deepEqual(installed, []);
    if (Install === "folder") continue;
    assert.match(app.text("#modal"), /有文件正在下载/);
    app.server.state.Download = { State: "已完成", SHA256: "x", Name: "a" };
    await app.click(go);
    if (Install === "android") assert.deepEqual(installed.splice(0), ["hash"]);
    else assert.equal(installs(), 1);
  }
  const lost = await start(group(), { android });
  Object.assign(lost.server.routes, { "update/status": () => release("ready", { Install: "android" }) });
  await lost.act("more");
  await lost.click("#modal [data-act=update-check]");
  lost.server.down = true;
  await lost.advance(4000);
  await lost.click("#modal [data-act=update-apk]");
  assert.deepEqual(installed, []);
  assert.match(lost.text("#modal"), /暂时无法确认/);
});
test("an automatic offer waits for typing and files, and never opens a dialog", async () => {
  let claims = 0;
  const android = { claimUpdateNotice: () => ++claims > 0 };
  const app = await start(group({ Download: { Running: true, State: "下载中", Name: "a", Received: 1, Total: 2 } }), { android });
  app.server.routes["update/status"] = () => release("available", { Install: "android" });
  app.server.routes["update/check"] = () => release("available", { Install: "android" });
  await app.advance(5000);
  assert.equal(claims, 0);
  app.server.state.Download = {};
  await app.advance(1200);
  await app.page("downloads");
  app.$("#file-url").focus();
  await app.advance(5000);
  assert.equal(claims, 0);
  app.doc.activeElement = app.doc.body;
  await app.advance(3500);
  assert.equal(claims, 1);
  assert.match(app.text("#update-notice"), /发现新版本 3\.6\.0/);
  assert.ok(!app.$("#modal").open);
  await app.act("update-dismiss");
  assert.ok(app.$("#update-notice").hidden);
});
test("the standalone download window stays on its own and admits losing the service", async () => {
  const app = await start({ Solo: true, Name: "", Version: "3.5.0", Devices: [], Lanes: [], Download: { Running: true, State: "下载中", Name: "a", Received: 1e6, Total: 2e6, Rate: 1e6 } });
  assert.equal(app.$("#nav"), null);
  assert.ok(app.$("[data-act=file-folder]") && app.$("[data-act=file-quit]"));
  assert.equal(app.$("#shareStrip"), null);
  app.server.down = true;
  await app.advance(5000);
  assert.match(app.text("#status"), /无法连接本机服务/);
  assert.match(app.text("#file-current"), /进度暂未更新/);
});
test("names from the group cannot inject markup", async () => {
  const evil = '"><img src=x onerror=alert(1)>';
  const app = await start(group({ Name: evil, Policy: evil, Devices: [device("host", evil, "Windows", { Active: true, Status: evil }), device(evil, evil, evil)], Lanes: [lane("system-host", "host", { Name: evil, Status: evil }), lane("x", "gone", { Name: evil })], Events: [{ At: "2027-01-02", Kind: evil, Message: evil }], Issue: "" }));
  for (const page of ["overview", "downloads", "diagnose", "events", "settings", "device"]) {
    app.run(`navigate("${page}", "host")`);
    await app.advance(1200);
    assert.deepEqual(app.all("#shell img").map((i) => i.getAttribute("src")).filter((v) => v !== "/logo.svg"), []);
  }
  await app.page("overview");
  await app.act("manual");
  assert.equal(app.all("#modal img").length, 0);
});

// ---- Styles ----------------------------------------------------------------
const css = web("app.css") + web("layout.css") + web("updates.css");
test("styles are balanced, self-contained and use defined variables", () => {
  assert.equal(css.split("{").length, css.split("}").length);
  assert.doesNotMatch(css, /url\(|@import|https?:/);
  const defined = new Set([...css.matchAll(/(--[\w-]+)\s*:/g)].map((m) => m[1]));
  for (const text of [css, ...scripts.map(web)])
    for (const [, name] of text.matchAll(/var\((--[\w-]+)\)/g)) assert.ok(defined.has(name) || name === "--c", name);
  const light = css.match(/:root \{([\s\S]*?)\n\}/)[1], dark = css.match(/:root\[data-theme="dark"\] \{([\s\S]*?)\n\}/)[1];
  const read = (block, k) => (block.match(new RegExp(`--${k}: (#[0-9a-f]{3,6});`)) || light.match(new RegExp(`--${k}: (#[0-9a-f]{3,6});`)))[1];
  const lum = (h) => {
    if (h.length === 4) h = "#" + [...h.slice(1)].map((c) => c + c).join("");
    const [r, g, b] = [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16) / 255).map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  for (const [theme, block] of [["light", light], ["dark", dark]]) {
    const ratio = (a, b) => { const [x, y] = [lum(read(block, a)), lum(read(block, b))].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };
    for (const [a, b] of [["ink", "panel"], ["muted", "panel"], ["muted", "bg"], ["muted", "hover"], ["muted", "tint"], ["muted", "field"], ["light", "panel"], ["link", "panel"], ["link", "tint"], ["link", "selected"], ["link", "hover"], ["ok-text", "ok-bg"], ["warn", "warnBg"], ["danger", "dangerBg"], ["danger", "panel"]])
      assert.ok(ratio(a, b) >= 4.5, `${theme} ${a} on ${b}: ${ratio(a, b).toFixed(2)}`);
    for (const [a, b] of [["control", "panel"], ["teal", "panel"], ["accent", "panel"], ["accent", "hover"], ["ok", "panel"], ["mid", "panel"]])
      assert.ok(ratio(a, b) >= 3, `${theme} ${a} on ${b}: ${ratio(a, b).toFixed(2)}`);
  }
});
test("text never drops below 12px and phones get 44px targets", () => {
  for (const [, px] of css.matchAll(/font-size:\s*([\d.]+)px/g)) assert.ok(px >= 12, px + "px");
  const touch = css.slice(css.indexOf("@media (pointer: coarse)"), css.indexOf("@media (max-width: 700px)"));
  for (const name of [".iconbtn", ".ghost", ".textbtn", ".tiny", ".secondary", ".primary", ".danger", ".linkbtn", ".segment button"]) assert.ok(touch.includes(name), name);
  assert.match(touch, /min-height: 44px/);
});
