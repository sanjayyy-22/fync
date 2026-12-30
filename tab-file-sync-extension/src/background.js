import { syncTabs } from "./tabs.js";
import { getDeviceId } from "./device.js";
import { getSession } from "./api.js";
import { S3_ORIGIN } from "./config.js";

// NOTE: MV3 requires event listeners to be registered synchronously at the top level.

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (msg?.type !== 'storage') return;
  // only the offscreen page may read tokens this way
  if (sender.id !== chrome.runtime.id || !sender.url?.endsWith('/offscreen.html')) return;
  if (!['get', 'set', 'remove'].includes(msg.op)) return;

  chrome.storage.local[msg.op](msg.arg).then(
    (value) => sendResponse({ ok: true, value }),
    (e) => sendResponse({ ok: false, error: e.message }),
  );
  return true; // keep the channel open for the async reply
});

// ---------- Tab sync ----------
let timer;
function scheduleSync(delay = 2000) {
  clearTimeout(timer);
  timer = setTimeout(() => syncTabs().catch((e) => console.error("syncTabs failed", e)), delay);
}

chrome.tabs.onCreated.addListener(() => scheduleSync());
chrome.tabs.onRemoved.addListener(() => scheduleSync());
chrome.tabs.onUpdated.addListener((_id, info) => {
  if (info.url || info.title || info.status === "complete") scheduleSync();
});

// ---------- Offscreen document plumbing ----------
let creating;
async function ensureOffscreen() {
  const ctx = await chrome.runtime.getContexts({ contextTypes: ["OFFSCREEN_DOCUMENT"] });
  if (ctx.length > 0) return;
  if (!creating) {
    creating = chrome.offscreen
      .createDocument({
        url: "offscreen.html",
        reasons: ["BLOBS"],
        justification: "Read downloaded files and upload them to cloud storage",
      })
      .finally(() => (creating = null));
  }
  await creating;
}

async function sendToOffscreen(msg) {
  const payload = { target: "offscreen", ...msg };
  await ensureOffscreen();
  try {
    await chrome.runtime.sendMessage(payload);
  } catch {
    // The document may have closed itself between the check and the send: recreate once and retry.
    await ensureOffscreen();
    await chrome.runtime.sendMessage(payload);
  }
}

// ---------- Download sync ----------
async function syncDownloadsEnabled() {
  const { syncDownloads = true } = await chrome.storage.local.get("syncDownloads");
  return syncDownloads;
}

// Files fetched from our own storage (i.e. downloads of synced links) must not be re-uploaded,
// otherwise two devices would bounce the same file back and forth forever.
function isOwnStorageUrl(item) {
  try {
    const own = new URL(S3_ORIGIN).origin;
    return [item.finalUrl, item.url].some((u) => u && new URL(u).origin === own);
  } catch {
    return false;
  }
}

chrome.downloads.onChanged.addListener(async (delta) => {
  try {
    if (delta.state?.current !== "complete") return;
    if (!(await syncDownloadsEnabled())) return;
    if (!(await getSession())) return;

    const [item] = await chrome.downloads.search({ id: delta.id });
    if (!item || item.incognito || item.exists === false || !item.filename) return;
    if (isOwnStorageUrl(item)) return;

    const ext = item.filename.split(".").pop().toLowerCase();
    const { ignoreExtensions = [] } = await chrome.storage.local.get("ignoreExtensions");
    if (ignoreExtensions.includes(ext)) return;

    await sendToOffscreen({
      type: "UPLOAD",
      item: {
        filename: item.filename,
        finalUrl: item.finalUrl,
        url: item.url,
        mime: item.mime,
        fileSize: item.fileSize,
      },
    });
  } catch (e) {
    console.error("download handler failed", e);
  }
});

// ---------- Lifecycle ----------
chrome.runtime.onStartup.addListener(() => scheduleSync(500));
chrome.runtime.onInstalled.addListener(async () => {
  await getDeviceId(); // create the id before the popup can race to do it
  scheduleSync(500);
});

// Heartbeat: refreshes "last seen" and recovers from missed events. (Expired files are cleaned up by the server.)
chrome.alarms.get("heartbeat", (alarm) => {
  if (!alarm) chrome.alarms.create("heartbeat", { periodInMinutes: 5 });
});
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "heartbeat") syncTabs({ force: true }).catch((e) => console.error(e));
});

// The popup pings us after sign-in so the first snapshot is sent immediately.
chrome.runtime.onMessage.addListener((msg) => {
  if (msg?.type === "SYNC_NOW") syncTabs({ force: true }).catch((e) => console.error(e));
});

// Renaming the device in the popup triggers a re-sync.
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === "local" && changes.deviceName) scheduleSync(500);
});