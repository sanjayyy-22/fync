// Offscreen document: has a DOM (XHR upload progress, Blob) and isn't killed after 30s like the service worker.
// Reads the downloaded file from disk and hands it to transfer.js.
import { getSession } from "./api.js";
import { getDeviceId, getDeviceName } from "./device.js";
import { uploadFile } from "./transfer.js";

let active = 0;
let idleTimer;

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg?.target !== "offscreen") return; // ignore messages meant for other contexts
  sendResponse({ ok: true }); // ack immediately; the work continues in the background
  run(msg).catch((e) => console.error("offscreen task failed", e));
});

async function run(msg) {
  clearTimeout(idleTimer);
  active++;
  try {
    if (msg.type === "UPLOAD") await handleUpload(msg.item);
  } finally {
    active--;
    if (active === 0) {
      // Close ourselves once idle; the service worker re-creates us when needed.
      idleTimer = setTimeout(() => {
        if (active === 0) window.close();
      }, 10_000);
    }
  }
}

function basename(path) {
  return path.split(/[\\/]/).pop() || "download";
}

function toFileUrl(path) {
  let p = path.replace(/\\/g, "/");
  if (!p.startsWith("/")) p = "/" + p; // Windows: C:/... -> /C:/...
  return "file://" + encodeURI(p).replace(/#/g, "%23").replace(/\?/g, "%3F");
}

async function readDownload(item) {
  const errors = [];

  // 1) Read the file straight from disk (needs "Allow access to file URLs" on the extension).
  try {
    const r = await fetch(toFileUrl(item.filename));
    if (r.ok) return await r.blob();
    errors.push(`disk: HTTP ${r.status}`);
  } catch (e) {
    errors.push(`disk: ${e.message}`);
  }

  // 2) Fall back to re-fetching the original URL with the browser's cookies (best effort).
  const src = item.finalUrl || item.url;
  if (/^https?:/i.test(src || "")) {
    try {
      const r = await fetch(src, { credentials: "include" });
      if (r.ok) return await r.blob();
      errors.push(`url: HTTP ${r.status}`);
    } catch (e) {
      errors.push(`url: ${e.message}`);
    }
  }

  throw new Error(`Couldn't read the file. Enable "Allow access to file URLs" for this extension. (${errors.join("; ")})`);
}

async function handleUpload(item) {
  if (!(await getSession())) return;
  const [deviceId, deviceName] = await Promise.all([getDeviceId(), getDeviceName()]);
  const result = await uploadFile({
    deviceId,
    deviceName,
    name: basename(item.filename),
    size: item.fileSize,
    mime: item.mime,
    readBlob: () => readDownload(item),
  });
  if (!result.ok) console.error("upload failed:", result.error);
}