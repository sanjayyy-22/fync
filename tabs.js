import { doc, setDoc, serverTimestamp } from "firebase/firestore";
import { auth, db } from "./firebase.js";
import { getDeviceId, getDeviceName, getPlatform } from "./device.js";

const MAX_TABS = 200; // keeps the device doc well under Firestore's 1 MiB limit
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

// Writes this device's tab snapshot to users/{uid}/devices/{deviceId}.
// `force` skips the unchanged check (used by the heartbeat to refresh "last seen").
export async function syncTabs({ force = false } = {}) {
  await auth.authStateReady();
  const user = auth.currentUser;
  if (!user) return;

  const [deviceId, name, tabs] = await Promise.all([getDeviceId(), getDeviceName(), collectTabs()]);

  const hash = JSON.stringify([name, tabs]);
  if (!force && hash === lastHash) return;

  await setDoc(doc(db, "users", user.uid, "devices", deviceId), {
    name,
    platform: getPlatform(),
    tabs,
    updatedAt: serverTimestamp(),
  });
  lastHash = hash;
}
