import { api, getSession } from "./api.js";
import { getDeviceId, getDeviceName, getPlatform } from "./device.js";

const MAX_TABS = 200; // the server also enforces this
const SKIP = /^(chrome|chrome-extension|chrome-search|chrome-untrusted|edge|about|devtools|view-source):/i;

let lastHash = "";

export async function collectTabs() {
  const tabs = await chrome.tabs.query({});
  return tabs
    .filter((t) => t.url && !t.incognito && !SKIP.test(t.url))
    .slice(0, MAX_TABS)
    .map((t) => ({
      title: (t.title || t.url).slice(0, 300),
      url: t.url.slice(0, 2000),
    }));
}

// Sends this device's tab snapshot to the server.
// `force` skips the unchanged check (used by the heartbeat to refresh "last seen").
export async function syncTabs({ force = false } = {}) {
  if (!(await getSession())) return;

  const [deviceId, name, tabs] = await Promise.all([getDeviceId(), getDeviceName(), collectTabs()]);
  const hash = JSON.stringify([name, tabs]);
  if (!force && hash === lastHash) return;

  await api("PUT", `/devices/${deviceId}`, { name, platform: getPlatform(), tabs });
  lastHash = hash;
}