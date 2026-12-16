import { syncTabs } from "./tabs.js";
import { getDeviceId } from "./device.js";

// NOTE: MV3 requires event listeners to be registered synchronously at the top level.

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

chrome.runtime.onStartup.addListener(() => scheduleSync(500));
chrome.runtime.onInstalled.addListener(async () => {
  await getDeviceId(); // create the id before the popup can race to do it
  scheduleSync(500);
});

// Heartbeat: refreshes "last seen" and recovers from any missed events.
chrome.alarms.get("heartbeat", (alarm) => {
  if (!alarm) chrome.alarms.create("heartbeat", { periodInMinutes: 5 });
});
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "heartbeat") syncTabs({ force: true }).catch((e) => console.error(e));
});

// The popup pings us after sign-in so the first snapshot is written immediately.
chrome.runtime.onMessage.addListener((msg) => {
  if (msg?.type === "SYNC_NOW") syncTabs({ force: true }).catch((e) => console.error(e));
});

// Renaming the device in the popup triggers a re-sync.
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === "local" && changes.deviceName) scheduleSync(500);
});
