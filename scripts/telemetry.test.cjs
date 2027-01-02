const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const app = fs.readFileSync(require.resolve("../web/app.js"), "utf8");
const pages = fs.readFileSync(require.resolve("../web/pages.js"), "utf8");
function setup() {
  let now = 1000;
  const ctx = vm.createContext({
    window: {addEventListener() {}}, document: {querySelector() {}}, Date: {now: () => now},
  });
  vm.runInContext(app + "\n" + pages.slice(pages.indexOf("function laneReading"),pages.indexOf("function exits()")), ctx);
  return (timestamp, bytes, shared, observed, online = true) => {
    now += 1100;
    ctx.input = {
      Unified: true, Online: online, HostID:"host", Mode:"pool", Rx:bytes, Tx:0, DownMbps:50, UpMbps:1,
      SampleMS:timestamp, Lanes:[
        {ID:"system-host", Rx:bytes, Mbps:15},
        {ID:"phone", Rx:shared, ObservedMS:observed, Available:true},
      ],
    };
    return vm.runInContext("S=input;collect(S); ({...latest,count:samples.length,label:laneReading(S.Lanes[1],latest.byLane.phone)})", ctx);
  };
}
test("cached host counters never produce zero/surge pairs, real zero still appears", () => {
  const sample = setup();
  assert.equal(sample(1000,0,0,10).rx,50);
  assert.equal(sample(1000,0,0,10).count,1);
  let next = sample(3000,20000000,1750000,1760);
  assert.equal(next.rx,80);
  assert.equal(next.byLane["system-host"],80);
  assert.equal(next.byLane.phone,8);
  assert.equal(sample(3000,20000000,1750000,1760).rx,80);
  assert.equal(sample(3000,20000000,1750000,1760).count,2);
  next = sample(7000,60000000,5250000,5260);
  assert.equal(next.rx,80);
  assert.equal(next.byLane.phone,8);
  next = sample(9000,60000000,5250000,7000);
  assert.equal(next.rx,0);
  assert.equal(next.byLane["system-host"],0);
  assert.equal(next.label,"等待新连接");
});
test("counter reset and disconnect clear stale rates", () => {
  const sample = setup();
  sample(1000,50000000,0,10);
  assert.equal(sample(3000,100,0,1760).count,1);
  const offline = sample(0,0,0,0,false);
  assert.equal(offline.rx,0);
  assert.equal(offline.tx,0);
});
