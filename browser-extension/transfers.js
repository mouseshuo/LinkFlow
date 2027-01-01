import { autoRequest, completed } from "./policy.js";
import { sendNative, version } from "./native.js";

const prefix = "pause:";
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));

export class Transfers {
  constructor(api, report, native = sendNative, check = version) {
    this.api = api;
    this.report = report;
    this.native = native;
    this.check = check;
    this.active = new Map();
    this.seen = new Set();
  }

  async item(id) {
    const [item] = await this.api.downloads.search({ id });
    return item;
  }

  async settings() {
    return (await this.api.storage.local.get("settings")).settings;
  }

  async forget(id) {
    await this.api.storage.local.remove(prefix + id);
    await this.api.alarms.clear(prefix + id);
  }

  // Only resume our own still-paused download. A reused ID must never be enough.
  async restore({ id, startTime }) {
    const current = await this.item(id);
    if (current?.id === id && current.startTime === startTime && current.incognito === false &&
        current.state === "in_progress" && current.paused && !current.error) {
      await this.api.downloads.resume(id);
    }
    await this.forget(id);
  }

  // Every worker instance recovers abandoned pauses before accepting new work.
  async recover(key = null) {
    const stored = await this.api.storage.local.get(key);
    if (key && !stored[key]) await this.api.alarms.clear(key);
    for (const [name, record] of Object.entries(stored)) {
      if (!name.startsWith(prefix) || !record?.startTime || name !== prefix + record.id ||
          this.active.has(record.id)) continue;
      this.seen.add(record.id + "/" + record.startTime);
      try {
        // A failed alarm API must not block a recovery we can perform right now.
        await this.api.alarms.create(name, { periodInMinutes: 1 }).catch(() => {});
        await this.restore(record);
        this.report("fallback");
      } catch {
        this.report("retry");
      }
    }
  }

  changed(delta) {
    const job = this.active.get(delta.id);
    if (!job) return;
    if (delta.paused?.current === false || (delta.state && delta.state.current !== "in_progress") ||
        delta.error?.current || delta.erased ||
        (delta.paused?.current === true && !job.pausing)) {
      job.released = true;
      job.stop();
    } else if (delta.danger || delta.filename || delta.url || delta.finalUrl ||
               delta.mime || delta.totalBytes) {
      if (job.pausing) job.stop();
    }
  }

  update(settings) {
    for (const job of this.active.values()) {
      if (!settings?.enabled || !settings.domains?.includes(job.host)) job.stop();
    }
  }

  async created(event) {
    const { id, startTime } = event;
    if (event.incognito !== false || event.paused || event.state !== "in_progress" ||
        event.byExtensionId || event.danger !== "safe" || event.error ||
        !startTime || !Number.isInteger(id) || this.active.has(id)) return;
    const token = id + "/" + startTime;
    if (this.seen.has(token)) return;
    this.seen.add(token);
    if (this.seen.size > 256) this.seen.delete(this.seen.values().next().value);

    const job = { host: "", pausing: false, released: false, stopped: false };
    const stopped = new Promise(resolve => {
      job.stop = () => { job.stopped = true; resolve(null); };
    });
    this.active.set(id, job);
    let marked = false;
    let paused = false;
    let success = false;
    try {
      const settings = await this.settings();
      if (!settings?.enabled || !settings.domains?.length) return;
      job.host = new URL(event.url).hostname;
      if (!settings.domains.includes(job.host)) return;

      // Chromium may not have assigned the filename at onCreated yet.
      let item;
      for (const wait of [0, 150, 400, 1000, 2000]) {
        if (wait) await Promise.race([delay(wait), stopped]);
        if (job.stopped) return;
        item = await this.item(id);
        if (item?.startTime !== startTime || item.paused || item.state !== "in_progress") return;
        if (item.filename && item.mime && item.finalUrl && item.totalBytes > 0) break;
      }
      const request = autoRequest(item, settings);
      if (!request || item.id !== id || item.url !== event.url || job.stopped) return;
      await this.check();
      if (job.stopped) return;

      const unchanged = async isPaused => {
        const config = await this.settings();
        const current = await this.item(id);
        const next = autoRequest(current, config, isPaused);
        return !job.stopped && current?.id === id && current.startTime === startTime &&
          current.filename === item.filename && current.mime === item.mime &&
          next?.url === request.url && next.expectedBytes === request.expectedBytes;
      };
      // Write the recovery record before pause, including when MV3 is suspended mid-call.
      const key = prefix + id;
      await this.api.storage.local.set({ [key]: { id, startTime } });
      marked = true;
      await this.api.alarms.create(key, { periodInMinutes: 1 });
      if (!await unchanged(false) || job.stopped) return;
      job.pausing = true;
      await this.api.downloads.pause(id);
      paused = true;
      if (!await unchanged(true) || job.stopped) return;
      this.report("running");
      const reply = await Promise.race([this.native(request), stopped]);
      if (!completed(reply, request) || !await unchanged(true) || job.stopped) return;
      await this.api.downloads.cancel(id);
      success = true;
    } catch {
      // Disconnects, refused pauses and failed cancellations all take the recovery path.
    } finally {
      try {
        if (marked) {
          if (paused && !success && !job.released) await this.restore({ id, startTime });
          else await this.forget(id);
        }
        if (paused) this.report(success ? "done" : job.released ? "released" : "fallback");
      } catch {
        this.report("retry");
      } finally {
        this.active.delete(id);
      }
    }
  }
}

export const recoveryAlarm = name => name.startsWith(prefix);
