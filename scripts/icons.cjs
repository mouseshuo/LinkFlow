// Optional brand rebuild. Install @resvg/resvg-js 2.6.2 in a tools folder.
const fs = require("node:fs");
const path = require("node:path");
const { Resvg } = require("@resvg/resvg-js");
const root = path.resolve(__dirname, "..");
const source = fs.readFileSync(path.join(root, "web", "logo.svg"));
const assets = path.join(root, "assets");
fs.mkdirSync(assets, { recursive: true });
const png = (size) => new Resvg(source, { fitTo: { mode: "width", value: size } }).render().asPng();
const sizes = [16, 24, 32, 48, 64, 128, 256];
const icons = sizes.map(png);
const ico = Buffer.alloc(6 + 16 * icons.length);
ico.writeUInt16LE(1, 2);
ico.writeUInt16LE(icons.length, 4);
let pos = ico.length;
icons.forEach((image, i) => {
  let row = 6 + 16 * i;
  ico[row] = ico[row + 1] = sizes[i] & 255;
  ico.writeUInt16LE(1, row + 4);
  ico.writeUInt16LE(32, row + 6);
  ico.writeUInt32LE(image.length, row + 8);
  ico.writeUInt32LE(pos, row + 12);
  pos += image.length;
});
fs.writeFileSync(path.join(assets, "LinkFlow.ico"), Buffer.concat([ico, ...icons]));
function container(type, data) {
  const prefix = Buffer.alloc(8);
  prefix.write(type, 0, "ascii");
  prefix.writeUInt32BE(data.length + 8, 4);
  return Buffer.concat([prefix, data]);
}
const icns = { icp4:16, icp5:32, icp6:64, ic07:128, ic08:256, ic09:512, ic10:1024, ic11:32, ic12:64, ic13:256, ic14:512 };
const list = Object.entries(icns).map(([tag, size]) => container(tag, png(size)));
fs.writeFileSync(path.join(assets, "LinkFlow.icns"), container("icns", Buffer.concat(list)));
