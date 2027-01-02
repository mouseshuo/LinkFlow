const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const source = fs.readFileSync(require.resolve("../web/updates.js"), "utf8");
const available = { Phase: "available", Install: "android", Latest: "3.3.3" };

function setup(...responses) {
  const calls = [], shown = [];
  let now = 1000;
  const context = vm.createContext({
    window: { LinkFlowAndroid: { claimUpdateNotice: () => true } },
    document: { hasFocus: () => true, addEventListener() {} },
    modal: { addEventListener() {}, open: false }, busy: false, key: "local",
    call: async route => {
      calls.push(route);
      return responses.shift();
    },
    Date: { now: () => now },
    setTimeout: fn => fn(),
  });
  vm.runInContext(source, context);
  context.drawUpdate = (s, auto) => shown.push([s.Phase, auto]);
  return { context, calls, shown, tick: context.checkOnOpen, advance: ms => now += ms };
}

test("startup checks without downloading and defers while pairing", async () => {
  const { context, calls, shown, tick } = setup({}, { Phase: "checking" }, available);
  await tick();
  context.modal.open = true;
  await tick();
  assert.deepEqual(shown, []);
  context.modal.open = false;
  await tick();
  context.window.linkFlowResumed();
  await tick();
  assert.deepEqual(shown, [["available", true]]);
  assert.deepEqual(calls, ["update/status", "update/check", "update/status"]);
});

test("no interruptions for current, offline, downloading or desktop", async () => {
  for (const phase of ["current", "error", "downloading"]) {
    const { tick, shown, calls } = setup({ Phase: phase }, { Phase: phase });
    await tick();
    await tick();
    assert.deepEqual(shown, []);
    if (phase === "downloading") assert.deepEqual(calls, ["update/status"]);
  }
  const { context, calls, tick } = setup();
  delete context.window.LinkFlowAndroid;
  await tick();
  assert.deepEqual(calls, []);
});

test("silent retry once, dismissed release stays quiet, later foreground rechecks", async () => {
  const { tick, context, calls, shown, advance } = setup({}, { Phase: "error" }, {}, available, {}, available);
  await tick();
  advance(30000);
  context.window.LinkFlowAndroid.claimUpdateNotice = () => false;
  await tick();
  await tick();
  assert.deepEqual(shown, []);
  advance(300000);
  context.window.LinkFlowAndroid.claimUpdateNotice = () => true;
  context.window.linkFlowResumed();
  await tick();
  await tick();
  assert.deepEqual(shown, [["available", true]]);
  assert.equal(calls.length, 6);
});

test("an installer already verified by the service is preserved", async () => {
  const { tick, calls, shown } = setup({ ...available, Phase: "ready" });
  await tick();
  await tick();
  assert.deepEqual(calls, ["update/status"]);
  assert.deepEqual(shown, [["ready", true]]);
});

test("only temporary cross-network errors retry and closing the dialog stops retries", async () => {
  const dialogs = fs.readFileSync(require.resolve("../web/dialogs.js"), "utf8");
  const input = { value: "lfc2.test" }, status = {}, queue = [];
  let attempts = 0, transient = true;
  const context = vm.createContext({
    $: id => id === "#invite-code" ? input : status,
    modal: { open: true }, document: { hidden: false }, busy: false,
    setTimeout: fn => queue.push(fn),
    action: async (op, args, msg, keep, onError) => {
      ++attempts;
      onError({ retryMobile: transient });
    },
  });
  vm.runInContext(dialogs, context);
  await context.joinGroup();
  assert.equal(queue.length, 1);
  queue.shift()();
  assert.equal(attempts, 2);
  context.modal.open = false;
  queue.shift()();
  assert.equal(attempts, 2);
  context.modal.open = true;
  transient = false;
  await context.joinGroup();
  assert.equal(queue.length, 0);
  transient = true;
  input.value = "lfc1.test";
  await context.joinGroup();
  assert.equal(queue.length, 0);
});
