"use strict";
// All artwork is local SVG. No remote icons, fonts or telemetry.
const strokePaths = {
  sync: "M20 4v6h-6M4 20v-6h6M20 10a8 8 0 0 0-14-3M4 14a8 8 0 0 0 14 3",
  sparkles: "m10 4 2.4 6.6L19 13l-6.6 2.4L10 22l-2.4-6.6L1 13l6.6-2.4ZM19 2v6m-3-3h6",
  home: "M3 4h7v7H3zM14 4h7v4h-7zM3 15h7v5H3zM14 12h7v8h-7z",
  rules:
    "M5 4h7a3 3 0 0 1 3 3v2M5 20h7a3 3 0 0 0 3-3V9m0 0-3 3m3-3 3 3M2 4a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0M2 20a1.5 1.5 0 1 0 3 0 1.5 1.5 0 1 0-3 0M15 9h6",
  history: "M3 5v5h5M3 10a9 9 0 1 1 2 8M12 7v5l3 2",
  pulse: "M2 12h5l3-9 4 18 3-9h5",
  search: "M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0M16 16l5 5",
  settings: "M3 6h9m4 0h5M3 17h4m4 0h10M16 6a2 2 0 1 1-4 0 2 2 0 1 1 4 0M11 17a2 2 0 1 1-4 0 2 2 0 1 1 4 0",
  plus: "M5 12h14M12 5v14",
  moon: "M20.7 13.3A9 9 0 0 1 10.6 3.2 9 9 0 1 0 20.7 13.3Z",
  sun: "M16.5 12a4.5 4.5 0 1 1-9 0 4.5 4.5 0 1 1 9 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5",
  switch: "M4 8h16l-4-4m4 12H4l4 4",
  power: "M12 2v10m-5-7a9 9 0 1 0 10 0",
  flash: "m13.5 2-11 12H11l-1 8 11-12h-8.5Z",
  check: "m4.5 12 5 5 10-10",
  close: "m6 6 12 12M6 18 18 6",
  globe: "M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 1 1 19 0M2.5 12h19M12 2.5c5.5 4 5.5 15 0 19-5.5-4-5.5-15 0-19Z",
  computer: "M3 5h18v12H3zM12 17v3M8 20h8",
  laptop: "M4 16V5h16v11M2 18h20l-2 2H4Z",
  router: "M4 14V5m16 9V5M2 14h20v6H2zM5 17h.1M8 17h.1M8 8a6 6 0 0 1 8 0m-6 2.5a3 3 0 0 1 4 0",
  tablet:
    "M6 2.7h12a1.3 1.3 0 0 1 1.3 1.3v16a1.3 1.3 0 0 1-1.3 1.3H6A1.3 1.3 0 0 1 4.7 20V4A1.3 1.3 0 0 1 6 2.7ZM11 18h2",
  wifi: "M2 8a16 16 0 0 1 20 0M5 12a11 11 0 0 1 14 0m-11 4a6 6 0 0 1 8 0M12 20h.01",
  time: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 7v5l3 2",
  shield: "m3.5 6 8.5-3.5L20.5 6v6c0 5-4.5 8-8.5 10-4-2-8.5-5-8.5-10Zm4.5 5 3 3 5-5",
  copy: "M9 8h12v13H9zM5 16H3V3h12v2",
  arrow: "m9 6 6 6-6 6",
  down: "M12 3v15m-6-6 6 6 6-6M4 21h16",
  up: "M12 19V4m-6 6 6-6 6 6",
  more: "M5 12h.2m6.7 0h.2m6.7 0h.2",
  menu: "M3 5h18M3 12h18M3 19h18",
  link: "M9 14 14 9m-5 2-2-2-4 4a5 5 0 0 0 7 7l4-4-1-1M10 8l4-4a5 5 0 0 1 7 7l-4 4-2-2",
  external: "M13 4h7v7m0-7L10 14M10 5H4v15h15v-6",
  info: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 11v6m0-10v.1",
  cloud: "M7 19h11a4.5 4.5 0 1 0-1.5-8.7 7 7 0 1 0-13 5A4 4 0 0 0 7 19Z",
  hub: "M8 3h8v5H8zM3 16h6v5H3zm12 0h6v5h-6zM12 8v4M6 16v-4h12v4",
  trash: "M4 6h16M9 6V3h6v3M6 6l1 15h10l1-15m-8 4v7m4-7v7",
  grid: "M3 5h18v14H3ZM3 10h18M9 10v9",
  edit: "m4 16 12-12 4 4L8 20l-5 1Z",
  folder: "M3 5h7l2 3h9v12H3Z",
  target: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0M12 1.5v4m0 13v4M1.5 12h4m13 0h4",
  assist: "M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7M2.5 20c0-4 2.6-6.2 6.5-6.2 1.4 0 2.6.3 3.6.8M17.5 12.5v8m-4-4h8M15.5 4.4a3.3 3.3 0 0 1 0 6",
  share: "M12 15V3m-4.5 4L12 2.5 16.5 7M5 11v9h14v-9",
  back: "m15 5-7 7 7 7",
  path: "M12 3v18m-6-6 6 6 6-6M6 9l6-6 6 6",
};
function icon(name, size = 18) {
  const fill =
    name === "windows"
      ? "M2 5l8-1.2V11H2zm9.5-1.4L22 2v9H11.5zM2 12.4h8V20l-8-1.3Zm9.5 0H22V22l-10.5-1.7Z"
      : name === "apple"
        ? "M17.4 2c.1 2.3-1.7 4.8-4.5 4.9-.2-2.3 2.1-4.8 4.5-4.9ZM20.8 16c-.6 2.6-2.9 6.3-5 6-1.5-.1-2-1.2-4.1-1.2-2 0-2.6 1.1-4 1.1C4.4 22 1.4 15.6 2.1 12c.5-3.7 3.6-5.7 6.4-5.3 1.3.2 2.1.9 3.2.9 1.2 0 2.9-1.4 5.3-1 1.5.2 2.9 1 3.5 2.1-3.9 2.4-3.2 6.4.3 7.3Z"
        : "";
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="${fill ? "currentColor" : "none"}" stroke="${fill ? "none" : "currentColor"}" stroke-width="${name === "more" ? 3.1 : 1.7}" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${fill || strokePaths[name] || strokePaths.computer}"/></svg>`;
}
function symbol(d) {
  return (
    { Windows: "windows", macOS: "apple", OpenWrt: "router", Android: "tablet", Linux: "computer" }[d?.Platform] ||
    "computer"
  );
}
function artwork(platform) {
  const mac = platform === "macOS",
    pad = platform === "Android",
    router = platform === "OpenWrt";
  const waves = Array.from(
    { length: 34 },
    (_, i) =>
      `<path d="M120 ${158 - i * 1.7} C 360 ${236 - i * 3.2} 420 ${-100 + i * 3.6} 642 ${62 + i * 2.4} S 942 ${128 - i * 2.1} 1070 ${90 - i * 2.4}" opacity="${0.82 - i * 0.016}"/>`,
  ).join("");
  const screen = Array.from(
    { length: 30 },
    (_, i) =>
      `<path d="M-8 ${41 + i * 1.94} C50 ${101 - i * 1.4} 66 ${11 + i * 4.1} 137 ${10 + i * 1.74} S240 ${74 - i} 274 -5" opacity="${0.78 - i * 0.018}"/>`,
  ).join("");
  const shell = router
    ? `<g transform="translate(7 7)">
 <ellipse cx="118" cy="130" rx="102" ry="7" fill="#483b91" opacity=".13"/>
 <g stroke="url(#antenna)" stroke-linecap="round" stroke-width="8"><path d="m49 88-15-70m55 64-4-74m61 74 4-74m37 80 15-70"/></g>
 <path d="M22 102 45 77q2-4 13-4h121q10 0 13 5l22 24v13q0 11-11 11H33q-11 0-11-11Z" fill="url(#stand)" stroke="#b5bbd6"/>
 <path d="M23 101 46 77q2-3 12-3h121q9 0 12 5l22 22q2 6-9 6H33q-11 0-10-6Z" fill="#fff"/>
 <path d="M27 112h182" stroke="#d3d7ed" stroke-width="1.2"/><circle cx="118" cy="118" r="2.4" fill="#14c989"/>
 <path fill="#c8d0e4" d="m106 93 7-8h10l-3 3h-5l-4 5Zm22-8-7 8h-10l3-3h5l4-5Z"/>
 </g>`
    : `<g transform="${mac ? "translate(7 9) scale(.95)" : pad ? "translate(32 0) scale(.75 1.05)" : "translate(0 0)"}">
 <ellipse cx="125" cy="${mac ? 138 : 148}" rx="${mac ? 119 : 78}" ry="5" opacity=".15" fill="#4c459b"/>
 ${!mac && !pad ? '<path d="M106 115h38l5 28h-48Z" fill="url(#stand)"/><rect x="85" y="142" rx="1.5" width="80" height="3.5" fill="url(#antenna)"/>' : ""}
 <rect x="20" y="7" rx="9" width="210" height="119" fill="#182342" stroke="#444f70"/>
 <g clip-path="url(#screen)"><rect x="25" y="12" width="200" height="109" fill="url(#sky)"/>
 <path d="M8 45C100 129 104 -11 185 9S232 28 248-17V128H7Z" fill="#506bff" opacity=".87"/>
 <path d="M18 81C77 105 107 22 161 23s64 52 102 1v105H15Z" fill="url(#ocean)"/>
 <path d="M18 108C80 11 90 151 148 75S238 47 267 31v104H8Z" fill="#171766"/>
 <g fill="none" stroke="#c0f7ff" stroke-width=".64">${screen}</g></g>
 ${mac ? '<path d="M2 125h246l-3 6q-4 4-17 4H22q-13 0-17-4Z" fill="url(#stand)"/><path d="M105 125h40l-4 4h-32Z" fill="#8992b5"/><path d="M112 11h26v4h-26Z" fill="#182342"/>' : ""}
 </g>`;
  return `<svg class="waves" viewBox="0 0 1040 180" preserveAspectRatio="none" aria-hidden="true"><g fill="none" stroke="currentColor" stroke-width="1">${waves}</g></svg>
 <svg class="illustration" viewBox="0 0 250 156" aria-hidden="true">
 <defs>
 <linearGradient id="sky" x1="0" y1="0" x2=".4" y2=".6"><stop stop-color="#afccff"/><stop offset=".52" stop-color="#e8f8ff"/><stop offset="1" stop-color="#a3b9ff"/></linearGradient>
 <linearGradient id="ocean" x2=".8" y2="1"><stop stop-color="#39c7ff"/><stop offset=".54" stop-color="#253ac6"/><stop offset="1" stop-color="#312281"/></linearGradient>
 <linearGradient id="stand" x2="0" y2="1"><stop stop-color="#687596"/><stop offset=".72" stop-color="#e1e6f5"/><stop offset="1" stop-color="#b2bcd6"/></linearGradient>
 <linearGradient id="antenna" gradientUnits="userSpaceOnUse" x2="0" y1="2" y2="147"><stop stop-color="#fff"/><stop offset=".54" stop-color="#dce1f2"/><stop offset="1" stop-color="#7e8ca6"/></linearGradient>
 <clipPath id="screen"><rect x="25" y="12" width="200" height="109" rx="4"/></clipPath></defs>${shell}</svg>`;
}
