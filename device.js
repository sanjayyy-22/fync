// Per-install device identity, stored in chrome.storage.local (shared by popup + service worker).

export async function getDeviceId() {
  const { deviceId } = await chrome.storage.local.get("deviceId");
  if (deviceId) return deviceId;
  const id = crypto.randomUUID();
  await chrome.storage.local.set({ deviceId: id });
  return id;
}

export function getPlatform() {
  return navigator.userAgentData?.platform || navigator.platform || "Unknown";
}

export async function getDeviceName() {
  const { deviceName } = await chrome.storage.local.get("deviceName");
  if (deviceName) return deviceName;
  const id = await getDeviceId();
  return `${getPlatform()} (${id.slice(0, 4)})`;
}

export async function setDeviceName(name) {
  const trimmed = (name || "").trim().slice(0, 60);
  if (trimmed) await chrome.storage.local.set({ deviceName: trimmed });
  else await chrome.storage.local.remove("deviceName"); // fall back to the default name
}
