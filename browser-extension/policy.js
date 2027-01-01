const minimum = 8 * 1024 * 1024;
const localSuffix = /\.(?:localhost|local|lan|internal|home|test|invalid|example|onion|arpa)$/;
const invalidName = /[<>:"/\\|?*\p{Cc}\p{Cf}]|^[.\s]|[.\s]$/u;
const executable = /\.(?:exe|ms[iup]|com|cmd|bat|ps1|pif|dll|scr|vbs|vbe|js|jse|mjs|hta|html?|jar|lnk|url|scf|reg|sh|app|dmg|pkg|apk|crx|iso|img|svg)(?:[ .]|$)/i;
const media = /\.(?:zip|7z|rar|tgz|gz|bz2|xz|zst|tar|lz4|pdf|epub|mp4|mkv|mov|webm|avi|mp3|m4a|flac|wav|ogg|jpe?g|png|gif|webp|tiff?|csv|tsv|parquet|h5|hdf5|npy|npz|safetensors|gguf)$/i;
const mimeTypes = /^(?:application\/(?:octet-stream|zip|x-zip-compressed|x-7z-compressed|x-rar-compressed|vnd\.rar|gzip|x-gzip|x-bzip2|x-xz|zstd|x-tar|pdf|epub\+zip|vnd\.apache\.parquet)|video\/(?:mp4|x-matroska|quicktime|webm|x-msvideo)|audio\/(?:mpeg|mp4|flac|wav|ogg)|image\/(?:jpeg|png|gif|webp|tiff)|text\/(?:csv|tab-separated-values))$/i;

export function domain(value) {
  if (typeof value !== "string") return null;
  const host = value.trim().toLowerCase();
  if (host.length > 253 || !/^[a-z0-9.-]+$/.test(host) || localSuffix.test(host)) return null;
  const labels = host.split(".");
  if (labels.length < 2 || !/[a-z]/.test(labels.at(-1)) ||
      !labels.every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) return null;
  try {
    return new URL("https://" + host).hostname === host ? host : null;
  } catch {
    return null;
  }
}

function safeName(name) {
  return typeof name === "string" && name.length > 0 && new TextEncoder().encode(name).length <= 190 &&
    !invalidName.test(name) && !/^(?:con|prn|aux|nul|com\d|lpt\d)(?:\.|$)/i.test(name);
}

export function manualRequest(raw) {
  try {
    const url = new URL(raw);
    if (!["https:", "http:"].includes(url.protocol) || url.username || url.password ||
        !domain(url.hostname) || url.href.length > 8192 || url.href.includes("?")) return null;
    url.hash = "";
    const filename = decodeURIComponent(url.pathname.split("/").at(-1));
    if (!safeName(filename) || !media.test(filename) || executable.test(filename)) return null;
    return { op: "download", url: url.href, filename, workers: 8 };
  } catch {
    return null;
  }
}

export function autoRequest(item, settings, paused = false) {
  if (settings?.enabled !== true || !Array.isArray(settings.domains) ||
      item?.state !== "in_progress" || item.paused !== paused || (paused && item.canResume !== true) ||
      !Number.isInteger(item.id) || !item.startTime || item.incognito !== false || item.byExtensionId ||
      item.danger !== "safe" || item.error || !Number.isSafeInteger(item.totalBytes) ||
      item.totalBytes <= minimum || !mimeTypes.test(item.mime) ||
      !item.url || item.url !== item.finalUrl || /[?#\\]/.test(item.url)) return null;

  const request = manualRequest(item.url);
  if (!request) return null;
  const url = new URL(request.url);
  if (url.protocol !== "https:" || url.port || !settings.domains.includes(url.hostname)) return null;
  const filename = item.filename?.split(/[\\/]/).at(-1);
  if (!safeName(filename) || !media.test(filename) || executable.test(filename) ||
      media.exec(filename)[0].toLowerCase() !== media.exec(request.filename)[0].toLowerCase()) return null;
  return { ...request, filename, automatic: true, expectedBytes: item.totalBytes };
}

export function completed(reply, request) {
  return reply?.ok === true && safeName(reply.name) && reply.name === request.filename &&
    Number.isSafeInteger(reply.bytes) &&
    reply.bytes > 0 && typeof reply.sha256 === "string" && /^[0-9a-f]{64}$/i.test(reply.sha256) &&
    (!request.automatic || (reply.bytes === request.expectedBytes && media.test(reply.name) &&
      !executable.test(reply.name)));
}
