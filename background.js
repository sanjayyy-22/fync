import { syncTabs } from "./tabs.js";
import { getDeviceId } from "./device.js";
import { auth } from "./firebase.js";
import { firebaseConfig } from "./config.js";

// NOTE: MV3 requires event listeners to be registered synchronously at the top level.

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

// Files fetched from our own bucket (i.e. downloads of synced links) must not be re-uploaded,
// otherwise two devices would bounce the same file back and forth forever.
function isOwnStorageUrl(item) {
  const u = item.finalUrl || item.url || "";
  return u.includes("firebasestorage.googleapis.com") && u.includes(`/b/${firebaseConfig.storageBucket}/`);
}

chrome.downloads.onChanged.addListener(async (delta) => {
  try {
    if (delta.state?.current !== "complete") return;
    if (!(await syncDownloadsEnabled())) return;
    await auth.authStateReady();
    if (!auth.currentUser) return;

    const [item] = await chrome.downloads.search({ id: delta.id });
    if (!item || item.incognito || item.exists === false || !item.filename) return;
    if (isOwnStorageUrl(item)) return;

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

// Heartbeat: refreshes "last seen", recovers from missed events, and purges expired downloads.
chrome.alarms.get("heartbeat", (alarm) => {
  if (!alarm) chrome.alarms.create("heartbeat", { periodInMinutes: 5 });
});
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name !== "heartbeat") return;
  syncTabs({ force: true }).catch((e) => console.error(e));
  auth
    .authStateReady()
    .then(() => (auth.currentUser ? sendToOffscreen({ type: "CLEANUP" }) : null))
    .catch((e) => console.error(e));
});

// The popup pings us after sign-in so the first snapshot is written immediately.
chrome.runtime.onMessage.addListener((msg) => {
  if (msg?.type === "SYNC_NOW") syncTabs({ force: true }).catch((e) => console.error(e));
});

// Renaming the device in the popup triggers a re-sync.
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === "local" && changes.deviceName) scheduleSync(500);
});
