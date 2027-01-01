export const host = "io.github.mouseshuo.linkflow";

export function sendNative(message, timeout = 30 * 60_000) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error("timeout")), timeout);
    try {
      chrome.runtime.sendNativeMessage(host, message, reply => {
        clearTimeout(timer);
        if (chrome.runtime.lastError) reject(new Error("disconnected"));
        else resolve(reply);
      });
    } catch (error) {
      clearTimeout(timer);
      reject(error);
    }
  });
}

export async function version() {
  const result = await sendNative({ op: "status" }, 4000);
  if (result?.ok !== true || typeof result.version !== "string" || !result.version) {
    throw new Error("unavailable");
  }
  return result.version;
}
