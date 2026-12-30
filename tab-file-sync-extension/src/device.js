import { storage } from "./storage.js";
// Per-install device identity, stored in chrome.storage.local (shared by popup + service worker).

export async function getDeviceId() {
  const { deviceId } = await storage.get("deviceId");
  if (deviceId) return deviceId;
  const id = crypto.randomUUID();
  await storage.set({ deviceId: id });
  return id;
}

export function getPlatform() {
  return navigator.userAgentData?.platform || navigator.platform || "Unknown";
}

export async function getDeviceName() {
  const { deviceName } = await storage.get("deviceName");
  if (deviceName) return deviceName;
  const id = await getDeviceId();
  return `${getPlatform()} (${id.slice(0, 4)})`;
}

export async function setDeviceName(name) {
  const trimmed = (name || "").trim().slice(0, 60);
  if (trimmed) await storage.set({ deviceName: trimmed });
  else await storage.remove("deviceName"); // fall back to the default name
}
